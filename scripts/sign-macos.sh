#!/usr/bin/env bash
# Signs a macOS .app bundle (or .dmg) with rcodesign.
#
# Modes:
# 1. Production Apple Developer ID signing (zero-warning direct launch after notarization):
#    Set APPLE_P12_PATH and APPLE_P12_PASSWORD (or APPLE_P12_PASSWORD_FILE).
#    Optional: set APPLE_API_KEY_JSON to also submit to Apple Notary Service & staple.
# 2. Ad-hoc fallback (development / local builds when no Apple Developer ID is configured):
#    Signs with ad-hoc Mach-O & bundle signatures so Apple Silicon can execute the app.
set -euo pipefail

TARGET="${1:?usage: sign-macos.sh <MewoSSH.app|MewoSSH.dmg>}"
RCODESIGN="${RCODESIGN:-rcodesign}"

if [ -d "$TARGET/Contents/Resources" ]; then
  find "$TARGET/Contents/Resources" -maxdepth 2 -name '*.dylib' -exec chmod 0755 {} +
fi
if [ -f "$TARGET/Contents/MacOS/MewoSSH" ]; then
  chmod 0755 "$TARGET/Contents/MacOS/MewoSSH"
fi

if [ -n "${APPLE_P12_PATH:-}" ]; then
  SIGN_ARGS=(
    sign
    --p12-file "$APPLE_P12_PATH"
    --code-signature-flags runtime
    --timestamp-url http://timestamp.apple.com/ts01
  )
  if [ -n "${APPLE_P12_PASSWORD_FILE:-}" ]; then
    SIGN_ARGS+=(--p12-password-file "$APPLE_P12_PASSWORD_FILE")
  elif [ -n "${APPLE_P12_PASSWORD:-}" ]; then
    SIGN_ARGS+=(--p12-password "$APPLE_P12_PASSWORD")
  fi
  "$RCODESIGN" "${SIGN_ARGS[@]}" "$TARGET"

  if [ -n "${APPLE_API_KEY_JSON:-}" ]; then
    "$RCODESIGN" notary-submit \
      --api-key-path "$APPLE_API_KEY_JSON" \
      --wait \
      --staple \
      "$TARGET"
  fi
else
  "$RCODESIGN" sign "$TARGET"
fi
