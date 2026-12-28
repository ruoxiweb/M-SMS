#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
VERSION="${VERSION:-0.3.0}"
ARCH="${ARCH:-$(uname -m)}"
GO_BIN="${GO_BIN:-go}"
NPM_BIN="${NPM_BIN:-npm}"

DIST_DIR="$ROOT_DIR/dist"
APP_DIR="$DIST_DIR/M-SMS.app"
DMG_STAGE="$DIST_DIR/dmg-stage"
DMG_OUT="$DIST_DIR/M-SMS-v${VERSION}-darwin-${ARCH}.dmg"

echo "==> Building M-SMS v${VERSION} (${ARCH})"
rm -rf "$APP_DIR" "$DMG_STAGE" "$DMG_OUT"
mkdir -p "$APP_DIR/Contents/MacOS" "$APP_DIR/Contents/Resources"

if [[ "${SKIP_FRONTEND:-0}" != "1" ]]; then
  echo "==> [1/5] Building React UI"
  (cd "$ROOT_DIR/frontend" && "$NPM_BIN" run build)
fi

echo "==> [2/5] Building Go backend (CGO + macOS PCSC.framework)"
(
  cd "$ROOT_DIR/backend"
  CGO_ENABLED=1 "$GO_BIN" build -ldflags="-s -w" -o "$APP_DIR/Contents/Resources/msms" ./cmd/msms
)

echo "==> [3/5] Installing AppIcon.icns"
SWIFT_CACHE="/tmp/msms-swift-cache"
mkdir -p "$SWIFT_CACHE"
cp "$ROOT_DIR/desktop/macos/Assets/M-SMS.icns" "$APP_DIR/Contents/Resources/AppIcon.icns"

echo "==> [4/5] Compiling 100% Native SwiftUI macOS App"
cp "$ROOT_DIR/desktop/macos/Info.plist" "$APP_DIR/Contents/Info.plist"
swiftc -O \
  -parse-as-library \
  -module-cache-path "$SWIFT_CACHE" \
  -framework SwiftUI \
  -framework AppKit \
  -framework UserNotifications \
  -o "$APP_DIR/Contents/MacOS/M-SMS" \
  "$ROOT_DIR/desktop/macos/MSMSApp.swift" \
  "$ROOT_DIR/desktop/macos/Models.swift" \
  "$ROOT_DIR/desktop/macos/AppStore.swift" \
  "$ROOT_DIR/desktop/macos/Views/GlassStyles.swift" \
  "$ROOT_DIR/desktop/macos/Views/DevicesView.swift" \
  "$ROOT_DIR/desktop/macos/Views/MessagesView.swift" \
  "$ROOT_DIR/desktop/macos/Views/ForwardersView.swift" \
  "$ROOT_DIR/desktop/macos/Views/ConsoleView.swift"

# Ad-hoc sign so macOS recognizes bundle integrity
codesign --force --deep --sign - "$APP_DIR"

echo "==> [5/5] Creating drag-and-drop DMG installer"
mkdir -p "$DMG_STAGE"
cp -R "$APP_DIR" "$DMG_STAGE/"
ln -s /Applications "$DMG_STAGE/Applications"

hdiutil create \
  -volname "M-SMS ${VERSION}" \
  -srcfolder "$DMG_STAGE" \
  -ov \
  -format UDZO \
  "$DMG_OUT"

rm -rf "$DMG_STAGE"
echo "==> Done!"
echo "    App: $APP_DIR"
echo "    DMG: $DMG_OUT"
