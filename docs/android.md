# Android setup, build and install

EXIT uses native modules (Seeker Connect, Mobile Wallet Adapter, MMKV, quick-crypto, Reanimated), so it needs a **development build**. Expo Go will not work.

## Requirements (React Native 0.88 / Expo SDK 58)

| Component | Version | How it gets installed |
|---|---|---|
| JDK | 17 | Install manually (tested with Temurin 17.0.21) |
| Android SDK platform | 37 (compileSdk), target 36, min 24 | Auto-downloaded by Gradle if SDK licenses are accepted |
| Build tools | 37.0.0 | Auto-downloaded by Gradle |
| NDK | 27.1.12297006 | Auto-downloaded by Gradle (about 2.4 GB) |
| Gradle | 9.4.1 (wrapper) | Downloaded by `gradlew` |
| Android Gradle Plugin | 9.2.1 | Gradle dependency |
| Kotlin | 2.2.0 | Gradle dependency |

`ANDROID_HOME` must point at your SDK (for example `~/Library/Android/sdk`). Seeker Connect requires compileSdk ≥ 36 and AGP ≥ 8.9.1; both are satisfied.

### Disk space

Budget **at least 12 GB free** before the first native build. On the dev machine, the NDK took 2.4 GB, Gradle dependencies 2.6 GB and build-tools/platform 0.6 GB. Native compile outputs come on top of that. The first build attempt failed with `No space left on device` at about 0.4 GB free.

## Build a debug APK

```bash
cd mobile
npm install
npx expo prebuild -p android          # regenerates mobile/android (gitignored)
cd android
./gradlew assembleDebug -PreactNativeArchitectures=arm64-v8a
```

The APK lands at `mobile/android/app/build/outputs/apk/debug/app-debug.apk`.

`-PreactNativeArchitectures=arm64-v8a` builds only the ABI used by Seeker and modern phones, which cuts native compile time and disk use by roughly 4x. Drop the flag to build all ABIs (needed for x86_64 emulators).

## Install and run

```bash
adb devices                                   # device or emulator must be listed
adb install -r mobile/android/app/build/outputs/apk/debug/app-debug.apk
adb reverse tcp:8081 tcp:8081                 # Metro, for the debug build
adb reverse tcp:8080 tcp:8080                 # EXIT backend on your machine
cd mobile && npm run dev                      # Metro dev server
```

With `adb reverse` in place, set `EXPO_PUBLIC_EXIT_API_URL=http://localhost:8080` in `mobile/.env`. Without it, the emulator default is `http://10.0.2.2:8080`.

To test wallets on an emulator, install a Mobile Wallet Adapter wallet (for example Solflare or Phantom from the Play Store image, or the Solana Mobile `fakewallet` sample).

## Release APK (signed)

Not produced yet. Steps:

1. Generate an upload keystore **outside the repo** (`*.jks`/`*.keystore` are gitignored).
2. Put the credentials in `~/.gradle/gradle.properties` (never in the repo).
3. Add a `signingConfigs.release` block via an Expo config plugin, so `prebuild` keeps it.
4. Run `./gradlew assembleRelease`.

## Push notifications (FCM)

1. Create a Firebase project and add an Android app with package `app.exit.mobile`.
2. Download `google-services.json` to `mobile/google-services.json` (gitignored), and set `"android": { "googleServicesFile": "./google-services.json" }` in `app.json`.
3. Download a service-account JSON for the backend. Point `FCM_CREDENTIALS_FILE` at it in `backend/.env`.
4. Rebuild the APK.

Without these files the app shows "FCM token unavailable", and the backend reports `push: "simulated"` in `/healthz`. In that mode it only logs pushes.
