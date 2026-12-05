#!/usr/bin/env bash
# Builds the Android debug APK: Go core -> .aar, web UI -> dist, then Gradle.
# Needs gomobile (go install golang.org/x/mobile/cmd/gomobile@latest && gomobile init),
# the Android SDK + NDK and a JDK. Override ANDROID_HOME / ANDROID_NDK_HOME if needed.
set -euo pipefail
cd "$(dirname "$0")/.."

export PATH="$PATH:$(go env GOPATH)/bin"
export ANDROID_HOME="${ANDROID_HOME:-$HOME/Android/Sdk}"
if [ -z "${ANDROID_NDK_HOME:-}" ]; then
  ANDROID_NDK_HOME="$(ls -d "$ANDROID_HOME"/ndk/* 2>/dev/null | sort -V | tail -1)"
  export ANDROID_NDK_HOME
fi

mkdir -p frontend/android/app/libs
gomobile bind -target=android -androidapi 24 -javapkg dev.ryurukov \
  -o frontend/android/app/libs/transferer.aar ./mobile

npm --prefix frontend run build
(cd frontend && npx cap sync android)
(cd frontend/android && ./gradlew assembleDebug)

echo "APK: frontend/android/app/build/outputs/apk/debug/app-debug.apk"
