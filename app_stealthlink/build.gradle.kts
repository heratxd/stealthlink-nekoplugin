plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
}

setupAll()

android {
    namespace = "io.nekohasekai.stealthlink"
    defaultConfig {
        applicationId = "io.nekohasekai.stealthlink"
        versionCode = 2
        versionName = "0.2.0"
    }
    packaging {
        jniLibs {
            useLegacyPackaging = true
        }
    }
}
