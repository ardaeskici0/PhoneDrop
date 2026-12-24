#!/bin/bash
# PhoneDrop: one command builds everything from one version number.
#   VERSION            -> Android versionName/versionCode, Windows file version, How to start.txt
#   android/           -> PhoneDrop.apk (signed with the key in ~/.phonedrop-signing, never in the project)
#   phonedrop/         -> PhoneDrop.exe (embeds the APK it just built)
#   release/           -> PhoneDrop.zip (exe, How to start.txt, licenses) and PhoneDrop.apk
set -euo pipefail
ROOT="$(cd "$(dirname "$0")" && pwd)"
VERSION="$(tr -d ' \n' < "$ROOT/VERSION")"
[[ "$VERSION" =~ ^[0-9]+\.[0-9]+$ ]] || { echo "VERSION must look like 1.5"; exit 1; }
MAJ=${VERSION%%.*}; MIN=${VERSION##*.}
CODE=$((MAJ * 100 + MIN))                  # 1.5 -> 105
KD="${PHONEDROP_SIGNING:-$HOME/.phonedrop-signing}"
# Android 14 framework classes from Maven (see README.md)
AJ="${ANDROID_JAR:-$HOME/.m2/repository/org/robolectric/android-all/14-robolectric-10818077/android-all-14-robolectric-10818077.jar}"
[ -f "$AJ" ] || { echo "Missing $AJ - see README.md"; exit 1; }
[ -f "$KD/release.jks" ] && [ -f "$KD/password" ] || { echo "No signing key in $KD - see README.md"; exit 1; }
# Use the installed Go (go.mod says which version is needed); never download another one silently.
[ -z "${PHONEDROP_GO:-}" ] || export PATH="$PHONEDROP_GO/bin:$PATH"
export GOTOOLCHAIN=local
mkdir -p "$ROOT/release"
echo "== PhoneDrop $VERSION (Android versionCode $CODE)"

# ---- Android ----------------------------------------------------------------
A="$ROOT/android"; rm -rf "$A/gen" "$A/obj" "$A/bin"; mkdir -p "$A/gen" "$A/obj" "$A/bin"
sed -E -i "s/android:versionCode=\"[0-9]+\"/android:versionCode=\"$CODE\"/; s/android:versionName=\"[^\"]+\"/android:versionName=\"$VERSION\"/" "$A/AndroidManifest.xml"
aapt package -f -m -J "$A/gen" -M "$A/AndroidManifest.xml" -S "$A/res" -I "$AJ"
# Fail the build on any Java error (javac can still write some .class files when others fail).
if ! javac -Xlint:-options -source 8 -target 8 -bootclasspath "$AJ:/usr/lib/android-sdk/platforms/android-23/android.jar" -d "$A/obj" $(find "$A/src" "$A/gen" -name '*.java') > "$A/bin/javac.log" 2>&1; then
  grep -v "Picked up" "$A/bin/javac.log"; echo "Java compile failed"; exit 1
fi
dalvik-exchange --dex --min-sdk-version=24 --output="$A/bin/classes.dex" "$A/obj"
aapt package -f -0 arsc -M "$A/AndroidManifest.xml" -S "$A/res" -A "$A/assets" -I "$AJ" -F "$A/bin/unsigned.apk"
(cd "$A/bin" && aapt add unsigned.apk classes.dex >/dev/null)
zipalign -f -p 4 "$A/bin/unsigned.apk" "$A/bin/aligned.apk"
apksigner sign --ks "$KD/release.jks" --ks-pass "file:$KD/password" --ks-key-alias phonedrop --out "$A/bin/PhoneDrop.apk" "$A/bin/aligned.apk"
apksigner verify "$A/bin/PhoneDrop.apk"
aapt dump badging "$A/bin/PhoneDrop.apk" | grep -q "versionName='$VERSION'" || { echo "APK version mismatch"; exit 1; }

# ---- Windows ----------------------------------------------------------------
P="$ROOT/phonedrop"
cp "$A/bin/PhoneDrop.apk" "$P/web/PhoneDrop.apk"
cat > "$P/app.rc" <<RC
1 ICON "app.ico"
1 VERSIONINFO
FILEVERSION $MAJ,$MIN,0,0
PRODUCTVERSION $MAJ,$MIN,0,0
FILEOS 0x40004
FILETYPE 0x1
BEGIN
  BLOCK "StringFileInfo"
  BEGIN
    BLOCK "040904B0"
    BEGIN
      VALUE "FileDescription", "PhoneDrop - share files with your phone"
      VALUE "ProductName", "PhoneDrop"
      VALUE "FileVersion", "$VERSION"
      VALUE "ProductVersion", "$VERSION"
      VALUE "OriginalFilename", "PhoneDrop.exe"
    END
  END
  BLOCK "VarFileInfo"
  BEGIN
    VALUE "Translation", 0x409, 1200
  END
END
RC
(cd "$P" && x86_64-w64-mingw32-windres --preprocessor=cat -O coff app.rc -o rsrc_windows_amd64.syso)
(cd "$P" && go vet ./... && GOOS=windows go vet ./...)
(cd "$P" && GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -buildvcs=false \
    -ldflags "-s -w -H windowsgui -X main.appVersion=$VERSION" -o "$ROOT/release/PhoneDrop.exe" .)

# ---- Package ----------------------------------------------------------------
R="$ROOT/release"; rm -f "$R/PhoneDrop.zip" "$R/PhoneDrop.apk" "$R/How to start.txt"
sed "s/@VERSION@/$VERSION/g" "$ROOT/How to start.txt.in" > "$R/How to start.txt"
cp "$A/bin/PhoneDrop.apk" "$R/PhoneDrop.apk"
printf 'PhoneDrop itself:\n\n' | cat - "$ROOT/LICENSE" <(printf '\n') "$ROOT/THIRD-PARTY-LICENSES.txt" > "$R/Licenses.txt"
(cd "$R" && zip -X -9 -q PhoneDrop.zip PhoneDrop.exe "How to start.txt" Licenses.txt)
# The zip must contain exactly these files - never keys or sources.
LIST=$(unzip -Z1 "$R/PhoneDrop.zip" | sort | tr '\n' '|')
[ "$LIST" = "How to start.txt|Licenses.txt|PhoneDrop.exe|" ] || { echo "Unexpected zip contents: $LIST"; exit 1; }
cmp -s "$A/bin/PhoneDrop.apk" "$P/web/PhoneDrop.apk" || { echo "embedded APK differs"; exit 1; }
echo "== Done:"; (cd "$R" && sha256sum PhoneDrop.exe PhoneDrop.apk && ls -la PhoneDrop.zip PhoneDrop.apk)
