plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
}

android {
    namespace = "io.github.adihotwaxlab.driftdrop"
    compileSdk = 36
    defaultConfig {
        applicationId = "io.github.adihotwaxlab.driftdrop"
        minSdk = 26
        targetSdk = 36
        versionCode = (System.getenv("VERSION_CODE") ?: "1").toInt()
        versionName = System.getenv("VERSION_NAME") ?: "dev"
    }
    buildTypes {
        release {
            isMinifyEnabled = false
            ndk { abiFilters += listOf("arm64-v8a", "armeabi-v7a") } // x86_64 is only for emulators
        }
    }
    // The Go program is packed as a "library", because Android only lets an app
    // run programs that the installer unpacked. See build-native.sh.
    lint { textReport = true }
    packaging { jniLibs { useLegacyPackaging = true; keepDebugSymbols += "**/*.so" } }
    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
}

kotlin { compilerOptions { jvmTarget.set(org.jetbrains.kotlin.gradle.dsl.JvmTarget.JVM_17) } }

dependencies { implementation("com.google.zxing:core:3.6.0") }
