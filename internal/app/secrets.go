package app

import (
	"context"
	"database/sql"

	"agentrelay/internal/im/dingtalk/dingtalksetup"
	"agentrelay/internal/im/lark/larksetup"
	"agentrelay/internal/secret"
)

// migrateSecrets moves the secrets an earlier version kept in the
// keychain into the secret file (design「密钥文件和重新配置应用」): the
// secret of every binding that is not removed (it has a line or a draft)
// and the setup page's pending entries. One the keychain lets this
// executable read is written to the file and deleted from the keychain;
// one another signature wrote (-25293) is left, and its line's connection
// reports secret_missing until the owner reconfigures the app (R3.5). No
// other keychain item is read or written; the log has references and
// outcomes, never values.
func migrateSecrets(ctx context.Context, db *sql.DB, dst secret.Store, src secret.Source, logf func(string, ...any)) {
	rows, err := db.QueryContext(ctx, `SELECT b.keychain_ref FROM binding b
		WHERE EXISTS (SELECT 1 FROM setup_profile p WHERE p.binding_id = b.id) ORDER BY b.id`)
	if err != nil {
		logf("app: secrets: reading the bindings: %v", err)
		return
	}
	var refs []string
	for rows.Next() {
		var ref string
		if rows.Scan(&ref) == nil {
			refs = append(refs, ref)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		logf("app: secrets: reading the bindings: %v", err)
		return
	}
	refs = append(refs, larksetup.PendingRef, dingtalksetup.PendingRef)
	for _, m := range secret.Migrate(dst, src, refs) {
		logf("app: secret %s from the keychain: %s", m.Ref, m.Outcome)
	}
}
