package lark

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"agentrelay/internal/im"
)

// ID is the channel ID (binding.channel, card.channel).
const ID im.ID = "lark"

// Platform is binding.platform of a Lark binding.
const Platform = "larksuite"

// KeychainService is the service of Lark app secrets in the secret file
// (the name is from when they were in the keychain); the
// account is the App ID.
const KeychainService = "agentrelay.lark"

// SecretRef is the binding.keychain_ref of an app's secret:
// "agentrelay.lark/<App ID>".
func SecretRef(appID string) string { return KeychainService + "/" + appID }

// ParseSecretRef splits a secret reference into the service and account.
func ParseSecretRef(ref string) (service, account string, ok bool) {
	service, account, ok = strings.Cut(ref, "/")
	if !ok || service == "" || account == "" {
		return "", "", false
	}
	return service, account, true
}

// SecretReader reads app secrets from the secret file (internal/secret.File).
type SecretReader interface {
	Get(service, account string) (string, error)
}

// line is an effective Lark binding: a binding row with an effective
// setup_profile. Its owner is the one whose events reach the scheduler.
type line struct {
	binding im.Binding
	ref     string // keychain_ref: the secret's "<service>/<account>"
}

// lines reads the effective Lark bindings, of app when it is not empty.
func lines(ctx context.Context, db *sql.DB, app string) ([]line, error) {
	q := `SELECT b.id, b.app_id, b.tenant_id, b.owner_user_id, b.owner_chat_id, b.keychain_ref
		FROM binding b JOIN setup_profile p ON p.binding_id = b.id AND p.effective = 1
		WHERE b.channel = ?`
	args := []any{string(ID)}
	if app != "" {
		q += ` AND b.app_id = ?`
		args = append(args, app)
	}
	rows, err := db.QueryContext(ctx, q+` ORDER BY b.id`, args...)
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
		out = append(out, l)
	}
	return out, rows.Err()
}

// errNoApp: no binding or held app owns the chat or message.
var errNoApp = errors.New("lark: no app for this chat")

// chatApp returns the app of the latest binding (draft or effective) whose
// private chat is chatID, and where its secret is.
func chatApp(ctx context.Context, db *sql.DB, chatID string) (app, ref string, err error) {
	err = db.QueryRowContext(ctx, `SELECT app_id, keychain_ref FROM binding WHERE channel = ? AND owner_chat_id = ?
		ORDER BY id DESC LIMIT 1`, string(ID), chatID).Scan(&app, &ref)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", errNoApp
	}
	return app, ref, err
}

// cardChat returns the chat of the card whose platform message is msgID.
func cardChat(ctx context.Context, db *sql.DB, msgID string) (string, error) {
	var chat string
	err := db.QueryRowContext(ctx, `SELECT chat_id FROM card WHERE channel = ? AND platform_id = ?`, string(ID), msgID).Scan(&chat)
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
		return im.Binding{}, "", errors.New("lark: not a Lark binding")
	}
	b.Channel = ID
	return b, ref, nil
}
