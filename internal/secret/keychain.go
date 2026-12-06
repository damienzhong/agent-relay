// Package secret stores application secrets as generic passwords in the
// macOS keychain. AgentRelay's own process reads and writes them through
// Security.framework (SecItemAdd, SecItemCopyMatching, SecItemUpdate,
// SecItemDelete), called with purego so the build stays CGO_ENABLED=0.
// Values never pass through /usr/bin/security or a command line.
//
// An item created this way trusts only the executable that created it
// (verification/task-1-v4.md P20). Keychain user interaction is turned off
// before the first call, so no authorization dialog ever appears: another
// executable, including a rebuilt ad-hoc signed development build (new
// cdhash), gets ErrAccessDenied, and the setup page asks the user to paste
// the credential again.
package secret

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

var (
	// ErrNotFound reports a missing keychain item.
	ErrNotFound = errors.New("secret: not found")
	// ErrAccessDenied reports an item this executable may not use: it was
	// written by another program, for example an earlier ad-hoc signed
	// build or /usr/bin/security. Reading it gives errSecAuthFailed
	// (-25293) and deleting it errSecInvalidOwnerEdit (-25244); Set refuses
	// to write over it. Get's caller asks the user to paste the credential
	// again; when Set or Delete report it, the old item has to be removed
	// in Keychain Access first.
	ErrAccessDenied = errors.New("secret: keychain item belongs to another program")
)

// StatusError is a Security.framework result other than the ones mapped to
// ErrNotFound and ErrAccessDenied.
type StatusError struct {
	Op     string
	Status int32 // OSStatus
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("secret: keychain %s failed (OSStatus %d)", e.Op, e.Status)
}

// OSStatus values (Security/SecBase.h).
const (
	errSecSuccess          = 0
	errSecDuplicateItem    = -25299
	errSecItemNotFound     = -25300
	errSecAuthFailed       = -25293
	errSecInvalidOwnerEdit = -25244
)

const kCFStringEncodingUTF8 = 0x08000100

// lib holds the CoreFoundation and Security functions and constants.
var lib struct {
	once sync.Once
	err  error

	release           func(ref uintptr)
	dictCreateMutable func(alloc uintptr, capacity int64, keyCallBacks, valueCallBacks uintptr) uintptr
	dictSetValue      func(dict, key, value uintptr)
	stringCreate      func(alloc uintptr, bytes []byte, n int64, encoding uint32, external bool) uintptr
	dataCreate        func(alloc uintptr, bytes []byte, n int64) uintptr
	dataGetLength     func(data uintptr) int64
	// CFDataGetBytes takes a CFRange {location, length}; two CFIndex
	// fields go in two registers, the same as two int64 arguments.
	dataGetBytes func(data uintptr, location, length int64, buf []byte)
	arrayCreate  func(alloc uintptr, values []uintptr, n int64, callBacks uintptr) uintptr
	getTypeID    func(ref uintptr) uint64
	dataTypeID   func() uint64

	itemAdd          func(attrs uintptr, result *uintptr) int32
	itemCopyMatching func(query uintptr, result *uintptr) int32
	itemUpdate       func(query, attrs uintptr) int32
	itemDelete       func(query uintptr) int32
	setInteraction   func(allowed bool) int32
	keychainOpen     func(path string, keychain *uintptr) int32
	keychainCreate   func(path string, passwordLength uint32, password []byte, promptUser bool, access uintptr, keychain *uintptr) int32

	// Addresses of the CFType callback structs.
	dictKeyCallBacks, dictValueCallBacks, arrayCallBacks uintptr
	// Values of the CFBooleanRef and CFStringRef constants.
	booleanTrue                                           uintptr
	class, classGenericPassword, attrService, attrAccount uintptr
	valueData, returnData, matchLimit, matchLimitOne      uintptr
	useKeychain, matchSearchList                          uintptr
}

// Init loads Security.framework and turns keychain user interaction off for
// the whole process (SecKeychainSetUserInteractionAllowed(false)). Set, Get
// and Delete call it first; the background calls it at startup so a
// failure shows up at once.
func Init() error {
	lib.once.Do(func() { lib.err = load() })
	return lib.err
}

func load() error {
	cf, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return fmt.Errorf("secret: load CoreFoundation: %w", err)
	}
	sec, err := purego.Dlopen("/System/Library/Frameworks/Security.framework/Security", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return fmt.Errorf("secret: load Security: %w", err)
	}
	funcs := []struct {
		h    uintptr
		name string
		fptr any
	}{
		{cf, "CFRelease", &lib.release},
		{cf, "CFDictionaryCreateMutable", &lib.dictCreateMutable},
		{cf, "CFDictionarySetValue", &lib.dictSetValue},
		{cf, "CFStringCreateWithBytes", &lib.stringCreate},
		{cf, "CFDataCreate", &lib.dataCreate},
		{cf, "CFDataGetLength", &lib.dataGetLength},
		{cf, "CFDataGetBytes", &lib.dataGetBytes},
		{cf, "CFArrayCreate", &lib.arrayCreate},
		{cf, "CFGetTypeID", &lib.getTypeID},
		{cf, "CFDataGetTypeID", &lib.dataTypeID},
		{sec, "SecItemAdd", &lib.itemAdd},
		{sec, "SecItemCopyMatching", &lib.itemCopyMatching},
		{sec, "SecItemUpdate", &lib.itemUpdate},
		{sec, "SecItemDelete", &lib.itemDelete},
		{sec, "SecKeychainSetUserInteractionAllowed", &lib.setInteraction},
		{sec, "SecKeychainOpen", &lib.keychainOpen},
		{sec, "SecKeychainCreate", &lib.keychainCreate},
	}
	for _, f := range funcs {
		sym, err := purego.Dlsym(f.h, f.name)
		if err != nil {
			return fmt.Errorf("secret: no %s: %w", f.name, err)
		}
		purego.RegisterFunc(f.fptr, sym)
	}
	addrs := []struct {
		h    uintptr
		name string
		dst  *uintptr
	}{
		{cf, "kCFTypeDictionaryKeyCallBacks", &lib.dictKeyCallBacks},
		{cf, "kCFTypeDictionaryValueCallBacks", &lib.dictValueCallBacks},
		{cf, "kCFTypeArrayCallBacks", &lib.arrayCallBacks},
	}
	for _, a := range addrs {
		sym, err := purego.Dlsym(a.h, a.name)
		if err != nil {
			return fmt.Errorf("secret: no %s: %w", a.name, err)
		}
		*a.dst = sym
	}
	consts := []struct {
		h    uintptr
		name string
		dst  *uintptr
	}{
		{cf, "kCFBooleanTrue", &lib.booleanTrue},
		{sec, "kSecClass", &lib.class},
		{sec, "kSecClassGenericPassword", &lib.classGenericPassword},
		{sec, "kSecAttrService", &lib.attrService},
		{sec, "kSecAttrAccount", &lib.attrAccount},
		{sec, "kSecValueData", &lib.valueData},
		{sec, "kSecReturnData", &lib.returnData},
		{sec, "kSecMatchLimit", &lib.matchLimit},
		{sec, "kSecMatchLimitOne", &lib.matchLimitOne},
		{sec, "kSecUseKeychain", &lib.useKeychain},
		{sec, "kSecMatchSearchList", &lib.matchSearchList},
	}
	for _, c := range consts {
		sym, err := purego.Dlsym(c.h, c.name)
		if err != nil {
			return fmt.Errorf("secret: no %s: %w", c.name, err)
		}
		if *c.dst = load64(sym); *c.dst == 0 {
			return fmt.Errorf("secret: %s is NULL", c.name)
		}
	}
	if st := lib.setInteraction(false); st != errSecSuccess {
		return &StatusError{Op: "SecKeychainSetUserInteractionAllowed", Status: st}
	}
	return nil
}

// load64 reads the pointer-sized value of the exported variable at addr
// (a framework's `const CFStringRef kSec…`). addr is reinterpreted through
// a pointer to the local copy, so no uintptr becomes a Go pointer.
func load64(addr uintptr) uintptr {
	return **(**uintptr)(unsafe.Pointer(&addr))
}

// keychain says where items live. The zero value is the user's default
// keychain for writes and the default search list for reads, that is the
// login keychain; tests use a keychain file of their own.
type keychain struct {
	ref uintptr // SecKeychainRef, 0 for the default
}

var defaultKeychain keychain

// Set creates or replaces the generic password for service and account.
// The value must be one non-empty line.
func Set(service, account, value string) error { return defaultKeychain.set(service, account, value) }

// Get returns the generic password for service and account: ErrNotFound
// when there is none, ErrAccessDenied when another program wrote it.
func Get(service, account string) (string, error) { return defaultKeychain.get(service, account) }

// Delete removes the item if it exists.
func Delete(service, account string) error { return defaultKeychain.delete(service, account) }

func check(service, account string) error {
	if service == "" || account == "" {
		return errors.New("secret: service and account must not be empty")
	}
	return Init()
}

func result(op string, st int32) error {
	switch st {
	case errSecSuccess:
		return nil
	case errSecItemNotFound:
		return ErrNotFound
	case errSecAuthFailed, errSecInvalidOwnerEdit:
		return ErrAccessDenied
	default:
		return &StatusError{Op: op, Status: st}
	}
}

// cfDict is a mutable CFDictionary and the CF objects it was given.
type cfDict struct {
	ref   uintptr
	owned []uintptr
}

func newDict() (*cfDict, error) {
	d := lib.dictCreateMutable(0, 0, lib.dictKeyCallBacks, lib.dictValueCallBacks)
	if d == 0 {
		return nil, errors.New("secret: CFDictionaryCreateMutable failed")
	}
	return &cfDict{ref: d}, nil
}

// put sets key to value; owned values are released with the dictionary.
func (d *cfDict) put(key, value uintptr, owned bool) error {
	if value == 0 {
		return errors.New("secret: could not create a CoreFoundation value")
	}
	if owned {
		d.owned = append(d.owned, value)
	}
	lib.dictSetValue(d.ref, key, value)
	return nil
}

func (d *cfDict) free() {
	for _, r := range d.owned {
		lib.release(r)
	}
	lib.release(d.ref)
}

func cfString(s string) uintptr {
	return lib.stringCreate(0, []byte(s), int64(len(s)), kCFStringEncodingUTF8, false)
}

// item returns the attributes naming one generic password. With search the
// keychain is a kSecMatchSearchList (queries, updates, deletes), otherwise
// kSecUseKeychain (adds).
func (kc keychain) item(service, account string, search bool) (*cfDict, error) {
	d, err := newDict()
	if err != nil {
		return nil, err
	}
	err = errors.Join(
		d.put(lib.class, lib.classGenericPassword, false),
		d.put(lib.attrService, cfString(service), true),
		d.put(lib.attrAccount, cfString(account), true),
	)
	if err == nil && kc.ref != 0 {
		if search {
			err = d.put(lib.matchSearchList, lib.arrayCreate(0, []uintptr{kc.ref}, 1, lib.arrayCallBacks), true)
		} else {
			err = d.put(lib.useKeychain, kc.ref, false)
		}
	}
	if err != nil {
		d.free()
		return nil, err
	}
	return d, nil
}

func (kc keychain) set(service, account, value string) error {
	if value == "" || strings.ContainsAny(value, "\r\n") {
		return errors.New("secret: value must be one non-empty line")
	}
	if err := check(service, account); err != nil {
		return err
	}
	attrs, err := kc.item(service, account, false)
	if err != nil {
		return err
	}
	defer attrs.free()
	if err := attrs.put(lib.valueData, lib.dataCreate(0, []byte(value), int64(len(value))), true); err != nil {
		return err
	}
	st := lib.itemAdd(attrs.ref, nil)
	if st != errSecDuplicateItem {
		return result("add", st)
	}
	// Any program may replace the data of an item it cannot read, and the
	// item keeps trusting only its creator: overwriting another program's
	// item would leave a value this executable cannot read back. Refuse
	// unless the item is ours.
	if _, err := kc.get(service, account); errors.Is(err, ErrNotFound) {
		return result("add", lib.itemAdd(attrs.ref, nil)) // deleted meanwhile
	} else if err != nil {
		return err
	}
	query, err := kc.item(service, account, true)
	if err != nil {
		return err
	}
	defer query.free()
	update, err := newDict()
	if err != nil {
		return err
	}
	defer update.free()
	if err := update.put(lib.valueData, lib.dataCreate(0, []byte(value), int64(len(value))), true); err != nil {
		return err
	}
	return result("update", lib.itemUpdate(query.ref, update.ref))
}

func (kc keychain) get(service, account string) (string, error) {
	if err := check(service, account); err != nil {
		return "", err
	}
	query, err := kc.item(service, account, true)
	if err != nil {
		return "", err
	}
	defer query.free()
	if err := errors.Join(
		query.put(lib.returnData, lib.booleanTrue, false),
		query.put(lib.matchLimit, lib.matchLimitOne, false),
	); err != nil {
		return "", err
	}
	var data uintptr
	if err := result("read", lib.itemCopyMatching(query.ref, &data)); err != nil {
		return "", err
	}
	if data == 0 {
		return "", &StatusError{Op: "read", Status: errSecSuccess}
	}
	defer lib.release(data)
	if lib.getTypeID(data) != lib.dataTypeID() {
		return "", errors.New("secret: keychain returned no data")
	}
	n := lib.dataGetLength(data)
	if n <= 0 {
		return "", nil
	}
	buf := make([]byte, n)
	lib.dataGetBytes(data, 0, n, buf)
	return string(buf), nil
}

func (kc keychain) delete(service, account string) error {
	if err := check(service, account); err != nil {
		return err
	}
	query, err := kc.item(service, account, true)
	if err != nil {
		return err
	}
	defer query.free()
	if err := result("delete", lib.itemDelete(query.ref)); err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	return nil
}
