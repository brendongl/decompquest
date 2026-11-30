#!/usr/bin/env bash
# Wrap darwin binaries into a universal-ish zip per arch: "Spare Cycles.app" (unsigned).
set -e
arm=$1; amd=$2; out=$3; ver=$4
for pair in "arm64:$arm" "x64:$amd"; do
  a=${pair%%:*}; bin=${pair#*:}
  d=$(mktemp -d); app="$d/Spare Cycles.app"
  mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"
  cp "$bin" "$app/Contents/MacOS/SpareCycles"; chmod +x "$app/Contents/MacOS/SpareCycles"
  cat > "$app/Contents/Info.plist" <<PL
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleName</key><string>Spare Cycles</string><key>CFBundleIdentifier</key><string>cafe.sparecycles</string>
<key>CFBundleExecutable</key><string>SpareCycles</string><key>CFBundleVersion</key><string>$ver</string>
<key>CFBundleShortVersionString</key><string>$ver</string><key>LSUIElement</key><true/>
</dict></plist>
PL
  (cd "$d" && zip -qr "SpareCycles-mac-$a.zip" "Spare Cycles.app")
  mv "$d/SpareCycles-mac-$a.zip" "$out/"
  rm -rf "$d"
done
