#!/bin/sh
# MewoSSH macOS (Apple Silicon) user installer
# Usage: curl -fsSL https://ssh.mewoo.us/downloads/install-macos.sh | sh
set -eu

DEFAULT_VERSION="2.0.10"
BASE_URL="${MEWOSSH_DOWNLOAD_BASE_URL:-https://ssh.mewoo.us/downloads}"
BASE_URL="${BASE_URL%/}"

say() {
  printf '%s\n' "$*"
}

die() {
  printf 'error: %s\n' "$*" >&2
  exit 1
}

OS="$(uname -s)"
ARCH="$(uname -m)"
if [ "$OS" != "Darwin" ]; then
  die "This installer is for macOS only (detected: $OS)."
fi
if [ "$ARCH" != "arm64" ]; then
  die "MewoSSH macOS builds currently target Apple Silicon (arm64); detected: $ARCH."
fi

command -v curl >/dev/null 2>&1 || die "curl is required."
command -v tar >/dev/null 2>&1 || die "tar is required."
command -v shasum >/dev/null 2>&1 || die "shasum is required."

TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/mewossh-install.XXXXXX")"
trap 'rm -rf "$TMP_DIR"' EXIT INT TERM

VERSION="${MEWOSSH_VERSION:-}"
if [ -z "$VERSION" ]; then
  if curl -fsSL "$BASE_URL/update-darwin-arm64.json" -o "$TMP_DIR/update.json" 2>/dev/null; then
    VERSION="$(sed -n 's/.*"version"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$TMP_DIR/update.json" | head -n 1)"
  fi
fi
if [ -z "$VERSION" ]; then
  VERSION="$DEFAULT_VERSION"
fi

ARCHIVE="mewossh-${VERSION}-darwin-arm64.tar.gz"
ARCHIVE_URL="${BASE_URL}/${ARCHIVE}"
CHECKSUM_URL="${BASE_URL}/SHA256SUMS.txt"

say "Downloading MewoSSH v${VERSION} (${ARCHIVE})..."
curl -fL --progress-bar "$ARCHIVE_URL" -o "$TMP_DIR/$ARCHIVE"

say "Verifying SHA-256 checksum..."
curl -fsSL "$CHECKSUM_URL" -o "$TMP_DIR/SHA256SUMS.txt"
EXPECTED_SHA="$(awk -v f="$ARCHIVE" '$2 == f || $2 == ("*" f) { print $1; exit }' "$TMP_DIR/SHA256SUMS.txt")"
[ -n "$EXPECTED_SHA" ] || die "Could not find checksum entry for ${ARCHIVE} in SHA256SUMS.txt."
ACTUAL_SHA="$(shasum -a 256 "$TMP_DIR/$ARCHIVE" | awk '{ print $1 }')"
if [ "$EXPECTED_SHA" != "$ACTUAL_SHA" ]; then
  die "SHA-256 mismatch for ${ARCHIVE}: expected ${EXPECTED_SHA}, got ${ACTUAL_SHA}"
fi
say "Checksum verified: ${ACTUAL_SHA}"

mkdir -p "$TMP_DIR/extract"
tar -xzf "$TMP_DIR/$ARCHIVE" -C "$TMP_DIR/extract"
APP_SRC="$TMP_DIR/extract/MewoSSH.app"
[ -x "$APP_SRC/Contents/MacOS/MewoSSH" ] || die "Extracted bundle is missing Contents/MacOS/MewoSSH."

chmod 0755 "$APP_SRC/Contents/MacOS/MewoSSH"
if [ -d "$APP_SRC/Contents/Resources" ]; then
  find "$APP_SRC/Contents/Resources" -maxdepth 2 -name '*.dylib' -exec chmod 0755 {} +
fi

if [ -n "${MEWOSSH_INSTALL_DIR:-}" ]; then
  INSTALL_DIR="$MEWOSSH_INSTALL_DIR"
elif [ -w "/Applications" ]; then
  INSTALL_DIR="/Applications"
else
  INSTALL_DIR="$HOME/Applications"
fi

mkdir -p "$INSTALL_DIR"
APP_DEST="$INSTALL_DIR/MewoSSH.app"
BACKUP_DEST=""
if [ -e "$APP_DEST" ]; then
  BACKUP_DEST="$INSTALL_DIR/.MewoSSH.app.old.$$"
  mv "$APP_DEST" "$BACKUP_DEST"
fi

if ! mv "$APP_SRC" "$APP_DEST"; then
  if [ -n "$BACKUP_DEST" ] && [ -e "$BACKUP_DEST" ]; then
    mv "$BACKUP_DEST" "$APP_DEST" || true
  fi
  die "Failed to install MewoSSH.app into ${INSTALL_DIR}."
fi

if [ -n "$BACKUP_DEST" ] && [ -e "$BACKUP_DEST" ]; then
  rm -rf "$BACKUP_DEST"
fi

say ""
say "Installed MewoSSH v${VERSION} to ${APP_DEST}"
say "Launch from Applications / Spotlight, or run:"
say "  open \"$APP_DEST\""
