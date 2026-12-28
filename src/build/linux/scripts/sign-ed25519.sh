#!/bin/sh
set -eu

# Signs a binary file with an Ed25519 private key (PEM or base64-encoded PEM)
# provided via AGENT_ED25519_PRIVATE_KEY, writing <file>.sig next to it.
# If AGENT_ED25519_PRIVATE_KEY is empty, exits 0 without creating a signature.

if [ $# -ne 1 ]; then
  echo "Usage: $0 <file>" >&2
  exit 1
fi

target="$1"
if [ ! -f "$target" ]; then
  echo "File not found: $target" >&2
  exit 1
fi

if [ -z "${AGENT_ED25519_PRIVATE_KEY:-}" ]; then
  echo "AGENT_ED25519_PRIVATE_KEY not set; skipping Ed25519 signature for $target"
  exit 0
fi

if ! command -v openssl >/dev/null 2>&1; then
  echo "openssl is required for Ed25519 signing" >&2
  exit 1
fi

key_file="$(mktemp)"
trap 'rm -f "$key_file"' EXIT
chmod 600 "$key_file"

case "$AGENT_ED25519_PRIVATE_KEY" in
  *"BEGIN "*PRIVATE\ KEY*)
    printf '%s\n' "$AGENT_ED25519_PRIVATE_KEY" > "$key_file"
    ;;
  *)
    printf '%s' "$AGENT_ED25519_PRIVATE_KEY" | base64 -d > "$key_file"
    ;;
esac

openssl pkeyutl -sign -inkey "$key_file" -rawin -in "$target" -out "${target}.sig"
echo "Signed $target -> ${target}.sig"
