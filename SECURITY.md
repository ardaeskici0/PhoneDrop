# Security

## Reporting a problem

Please don't open a public issue for a security problem. Use **Security > Report a vulnerability** on this repository's GitHub page, which is private. Say which version you use and how to reproduce it.

Only the latest version gets fixes.

## How it works

- **Encryption.** The PC makes its own certificate on first start. Everything between phone and PC goes over TLS 1.2 or 1.3, and the app accepts only that exact certificate.
- **Linking.** Both screens show a 6-digit code made from the certificate and one random number from each side. The PC commits to its number before it sees the phone's, so a device in the middle can't choose the code. It could only keep asking for new ones, so the PC allows 5 requests a minute per device and 10 in total. That leaves it a chance of about 1 in 30,000 while you link a phone. Linking needs a click on the PC.
- **Keys.** Each phone has its own key. The PC stores only its hash; the phone stores it encrypted with the Android Keystore where the phone supports that. Removing a phone on the PC also cuts its running transfers.
- **Network.** PhoneDrop only announces itself on networks Windows calls private, and its firewall rule covers only those and only its own ports.
- **Files.** Shared files are never shown as web pages. Uploads that would leave less than 1 GB free are refused. Windows, program and settings folders can't be shared.

## Known limits

- No professional security audit has been done.
- A linked phone can read, add and remove every file in the shared folder. Use a folder just for PhoneDrop.
- Installing the app from the QR code means accepting a browser warning, so for that one download you trust the network you are on. Do it at home, or install the APK another way.
- Without the app, a phone's browser can't check the certificate the way the app does. The app is safer.
- While PhoneDrop is open, every program on the PC can use it like you can, also those of other people signed in to the same PC. Close it on a PC you share.
- Windows' "came from another computer" mark on received files, which makes Windows check programs before they run, only works on NTFS drives. Most USB sticks (FAT32, exFAT) can't store it.
- PhoneDrop is made for a home network. Don't forward its port to the internet.
