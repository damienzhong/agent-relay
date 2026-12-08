package dingtalk

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"agentrelay/internal/im"
)

// ID is the channel ID (binding.channel, card.channel).
const ID im.ID = "dingtalk"

// Platform is binding.platform of a DingTalk binding.
const Platform = "dingtalk"

// KeychainService is the service of DingTalk app secrets in the secret file
// (the name is from when they were in the keychain); the
// account is the app's Client ID. (The old path's client_id and
// client_secret accounts are in the same service; no Client ID has those
// names.)
const KeychainService = "agentrelay.dingtalk"

// SecretRef is the binding.keychain_ref of an app's secret:
// "agentrelay.dingtalk/<Client ID>".
func SecretRef(clientID string) string { return KeychainService + "/" + clientID }

// ParseSecretRef splits a secret reference into the service and account.
func ParseSecretRef(ref string) (service, account string, ok bool) {
	service, account, ok = strings.Cut(ref, "/")
	if !ok || service == "" || account == "" {
		return "", "", false
	}
	return service, account, true
}

// AppID is binding.app_id and im.Event.AppID of a DingTalk robot: the app's
// Client ID (an enterprise internal app's robot code) and the robot's
// chatbotUserId, so im.Check compares both. A Client ID has no "/".
func AppID(clientID, chatbotUserID string) string { return clientID + "/" + chatbotUserID }

// ClientOf returns the Client ID part of an AppID.
func ClientOf(appID string) string {
	c, _, _ := strings.Cut(appID, "/")
	return c
}

// SecretReader reads app secrets from the secret file (internal/secret.File).
type SecretReader interface {
	Get(service, account string) (string, error)
}

// line is an effective DingTalk binding: a binding row with an effective
// setup_profile. Its owner is the one whose events reach the scheduler.
type line struct {
	binding im.Binding
	ref     string // keychain_ref: the secret's "<service>/<account>"
}

// lines reads the effective DingTalk bindings, of app clientID when it is
// not empty.
func lines(ctx context.Context, db *sql.DB, clientID string) ([]line, error) {
	rows, err := db.QueryContext(ctx, `SELECT b.id, b.app_id, b.tenant_id, b.owner_user_id, b.owner_chat_id, b.keychain_ref
		FROM binding b JOIN setup_profile p ON p.binding_id = b.id AND p.effective = 1
		WHERE b.channel = ? ORDER BY b.id`, string(ID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []line
	for rows.Next() {
		var l line
		l.binding.Channel = ID
		if err := rows.Scan(&l.binding.ID, &l.binding.AppID, &l.binding.Tenant, &l.binding.OwnerID, &l.binding.ChatID, &l.ref); err != nil {
			return nil, err
		}
		if clientID == "" || ClientOf(l.binding.AppID) == clientID {
			out = append(out, l)
		}
	}
	return out, rows.Err()
}

// errNoApp: no binding or held app owns the chat or card.
var errNoApp = errors.New("dingtalk: no app for this chat")

// chatOwner is the app and the owner of a private chat.
type chatOwner struct {
	app    string // binding.app_id: Client ID and chatbotUserId
	client string // Client ID: the robot code of the sends
	staff  string // the owner's staffId: the receiver of the sends
	ref    string // where the app's secret is
	tmpl   string // the line's card template: "" sends StandardCards
}

// chatApp returns the app and owner of the latest binding (draft or
// effective) whose private chat is chatID.
func chatApp(ctx context.Context, db *sql.DB, chatID string) (chatOwner, error) {
	var app string
	var o chatOwner
	err := db.QueryRowContext(ctx, `SELECT app_id, owner_user_id, keychain_ref, card_template_id FROM binding WHERE channel = ? AND owner_chat_id = ?
		ORDER BY id DESC LIMIT 1`, string(ID), chatID).Scan(&app, &o.staff, &o.ref, &o.tmpl)
	if errors.Is(err, sql.ErrNoRows) {
		return chatOwner{}, errNoApp
	}
	o.app, o.client = app, ClientOf(app)
	return o, err
}

// cardChat returns the chat of the card whose cardBizId is bizID.
func cardChat(ctx context.Context, db *sql.DB, bizID string) (string, error) {
	var chat string
	err := db.QueryRowContext(ctx, `SELECT chat_id FROM card WHERE channel = ? AND platform_id = ?`, string(ID), bizID).Scan(&chat)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errNoApp
	}
	return chat, err
}

// Binding reads binding id (draft or effective) as an im.Binding, and
// where its app's secret is. The setup provider uses it for the
// verification of a draft.
func Binding(ctx context.Context, db *sql.DB, id int64) (im.Binding, string, error) {
	b := im.Binding{ID: id}
	var channel, ref string
	err := db.QueryRowContext(ctx, `SELECT channel, app_id, tenant_id, owner_user_id, owner_chat_id, keychain_ref FROM binding WHERE id = ?`, id).
		Scan(&channel, &b.AppID, &b.Tenant, &b.OwnerID, &b.ChatID, &ref)
	if err != nil {
		return im.Binding{}, "", err
	}
	if channel != string(ID) {
		return im.Binding{}, "", errors.New("dingtalk: not a DingTalk binding")
	}
	b.Channel = ID
	return b, ref, nil
}
