#!/bin/bash
# Creates, once per Mac, the self-signed code signing identity
# "AgentRelay Local" in the login keychain. scripts/build-app.sh signs with
# it when it is there. Its designated requirement is the bundle identifier
# plus this certificate, which stays the same from build to build; an ad hoc
# signature's is the build's cdhash, so every new build lost the login item
# (launchd) and the keychain items (secret_locked) until the owner turned
# the login item off and on and pasted the secrets again.
#
# The identity only works on this Mac; packages for other people stay ad
# hoc or get the Developer ID (scripts/package.sh --sign). Trusting it for
# code signing asks for the login password once. Remove it in Keychain
# Access (「我的证书」→ AgentRelay Local) to go back to ad hoc builds.
set -euo pipefail
name="AgentRelay Local"
keychain="$HOME/Library/Keychains/login.keychain-db"
if security find-identity -v -p codesigning "$keychain" | grep -qF "\"$name\""; then
	echo "$name is already in the login keychain"
	exit 0
fi
# /usr/bin/openssl (LibreSSL) writes a PKCS#12 that security import reads.
openssl=/usr/bin/openssl
work=$(mktemp -d)
trap 'rm -f "$work"/key.pem "$work"/cert.pem "$work"/id.p12 "$work"/ext.cnf; rmdir "$work"' EXIT
cat >"$work/ext.cnf" <<EOF
[req]
distinguished_name = dn
x509_extensions = ext
prompt = no
[dn]
CN = $name
[ext]
basicConstraints = critical, CA:false
keyUsage = critical, digitalSignature
extendedKeyUsage = critical, codeSigning
EOF
"$openssl" req -x509 -newkey rsa:2048 -nodes -days 3650 -config "$work/ext.cnf" \
	-keyout "$work/key.pem" -out "$work/cert.pem" 2>/dev/null
pass=$("$openssl" rand -hex 16)
"$openssl" pkcs12 -export -inkey "$work/key.pem" -in "$work/cert.pem" -name "$name" \
	-passout "pass:$pass" -out "$work/id.p12"
security import "$work/id.p12" -k "$keychain" -P "$pass" -T /usr/bin/codesign >/dev/null
security add-trusted-cert -r trustRoot -p codeSign -k "$keychain" "$work/cert.pem"
security find-identity -v -p codesigning "$keychain" | grep -F "\"$name\""
echo "created $name"
