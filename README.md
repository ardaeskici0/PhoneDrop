# PhoneDrop

Send files between a Windows PC and an Android phone over your own Wi‑Fi. No account, no cloud, no cable.

![The PhoneDrop window on the PC](docs/pc.png)

- **Phone to PC:** in Gallery or any app, tap Share > PhoneDrop > Send.
- **PC to phone:** drag files or folders onto the PhoneDrop window, then download them in the app.
- Big transfers continue after the Wi‑Fi drops, and while you use other apps.
- Encrypted, and each phone is linked with a 6-digit code. Remove a lost phone with one click.

## Install

You need Windows 10 or 11 and Android 7 or newer, both on the same private network.

1. Download `PhoneDrop.zip` from this repository's **Releases** page, unzip it on the PC and start `PhoneDrop.exe`. The program isn't signed with a paid certificate, so Windows may warn you: **More info > Run anyway**.
2. Scan the QR code in the window with the phone to install the app.
3. Open the app and tap your PC. Click **Allow** on the PC only if both show the same code.

The zip includes a longer guide, `How to start.txt`.

## Before you rely on it

- It is young, and nobody independent has reviewed its security. See [SECURITY.md](SECURITY.md) for how it works and its limits.
- A linked phone can see every file in the shared folder. Use a folder just for PhoneDrop.
- It is for home networks. Don't open its port to the internet.

## Build it yourself

On Debian or Ubuntu, with Go 1.27.5 or newer:

```sh
sudo apt install aapt apksigner zipalign dalvik-exchange libandroid-23-java \
                 binutils-mingw-w64-x86-64 default-jdk maven zip

# Android 14 framework classes, to compile against
mvn dependency:get -Dartifact=org.robolectric:android-all:14-robolectric-10818077 -Dtransitive=false

# Your own signing key. Keep it private and backed up: updates must use the same one.
mkdir -p -m 700 ~/.phonedrop-signing
(umask 077; openssl rand -hex 16 | tr -d '\n' > ~/.phonedrop-signing/password)
keytool -genkeypair -keystore ~/.phonedrop-signing/release.jks -alias phonedrop \
        -keyalg RSA -keysize 3072 -validity 10000 -dname CN=PhoneDrop \
        -storepass:file ~/.phonedrop-signing/password

bash build-all.sh     # result: release/
```

An app you build has a different signature, so Android won't install it over the released one. Uninstall that first.

Tests for the PC program: `cd phonedrop && go test ./...`

| Folder | What it is |
| --- | --- |
| `phonedrop/` | The Windows program (Go, no third-party Go packages) and its page |
| `android/` | The Android app (Java) |
| `art/` | Script that draws the illustrations for both |

## License

[MIT](LICENSE). Parts made by others are listed in [THIRD-PARTY-LICENSES.txt](THIRD-PARTY-LICENSES.txt).
