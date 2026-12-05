// Package secret stores application secrets in the macOS login keychain via
// /usr/bin/security. Values are passed on stdin, never as arguments.
package secret

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

const securityBin = "/usr/bin/security"

// ErrNotFound reports a missing keychain item.
var ErrNotFound = errors.New("secret: not found")

// Set creates or replaces the generic password for service and account.
func Set(service, account, value string) error {
	if strings.ContainsAny(value, "\r\n") || value == "" {
		return errors.New("secret: value must be one non-empty line")
	}
	q := func(s string) string { return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"` }
	cmd := exec.Command(securityBin, "-i")
	cmd.Stdin = strings.NewReader(fmt.Sprintf("add-generic-password -U -s %s -a %s -w %s\n", q(service), q(account), q(value)))
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil || stderr.Len() > 0 {
		return fmt.Errorf("secret: keychain write failed for %s/%s", service, account)
	}
	return nil
}

// Get returns the generic password for service and account.
func Get(service, account string) (string, error) {
	out, err := exec.Command(securityBin, "find-generic-password", "-s", service, "-a", account, "-w").Output()
	if err != nil {
		return "", ErrNotFound
	}
	return strings.TrimRight(string(out), "\n"), nil
}

// Delete removes the item if it exists.
func Delete(service, account string) error {
	err := exec.Command(securityBin, "delete-generic-password", "-s", service, "-a", account).Run()
	if err != nil {
		if _, getErr := Get(service, account); errors.Is(getErr, ErrNotFound) {
			return nil
		}
		return fmt.Errorf("secret: keychain delete failed for %s/%s", service, account)
	}
	return nil
}
