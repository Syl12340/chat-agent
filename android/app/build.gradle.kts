import java.util.Base64

plugins { id("com.android.application") }

val devSigningKey = rootProject.file("../.cache/android-dev/debug.keystore")
val productionSigning = listOf("KEYSTORE", "STORE_PASSWORD", "KEY_ALIAS", "KEY_PASSWORD")
    .map { providers.environmentVariable("CHAT_ANDROID_PROD_$it").orNull }
val hasProductionSigning = productionSigning.all { !it.isNullOrBlank() }
val productionPin = pinFrom("CHAT_ANDROID_PROD_WIRE_PUBLIC_KEY")

fun pinFrom(variable: String): String {
    val path = providers.environmentVariable(variable).orNull ?: return ""
    val lines = file(path).readLines().map { it.trim() }.filter { it.isNotEmpty() }
    require(lines.size >= 3 && lines.first() == "-----BEGIN PUBLIC KEY-----" &&
        lines.last() == "-----END PUBLIC KEY-----") { "$variable must name a PEM public key." }
    val pin = lines.drop(1).dropLast(1).joinToString("")
    require(pin.matches(Regex("[A-Za-z0-9+/=]{60,512}")) && Base64.getDecoder().decode(pin).isNotEmpty()) {
        "$variable contains an invalid public key."
    }
    return pin
}

android {
    namespace = "dev.chatagent.ai"
    compileSdk = 36
    defaultConfig {
        applicationId = "dev.chatagent.ai"
        minSdk = 26
        targetSdk = 36
        versionCode = providers.gradleProperty("chatVersionCode").orElse("141").get().toInt()
        versionName = providers.gradleProperty("chatVersionName").orElse("0.7.103").get()
    }
    buildFeatures { buildConfig = true }
    signingConfigs {
        create("development") {
            storeFile = devSigningKey
            storePassword = "android"
            keyAlias = "chat-agent-development"
            keyPassword = "android"
            storeType = "PKCS12"
        }
        if (hasProductionSigning) {
            create("production") {
                storeFile = file(productionSigning[0]!!)
                storePassword = productionSigning[1]
                keyAlias = productionSigning[2]
                keyPassword = productionSigning[3]
            }
        }
    }
    buildTypes {
        debug {
            applicationIdSuffix = ".dev"
            versionNameSuffix = "-debug"
            signingConfig = signingConfigs.getByName("development")
            buildConfigField("String", "WIRE_PUBLIC_KEY", "\""+pinFrom("CHAT_ANDROID_DEV_WIRE_PUBLIC_KEY")+"\"")
        }
        release {
            // Keep the installed production channel's application ID. The
            // release certificate must match its existing signing lineage.
            applicationIdSuffix = ".debug"
            isMinifyEnabled = false
            signingConfig = signingConfigs.findByName("production")
            buildConfigField("String", "WIRE_PUBLIC_KEY", "\"$productionPin\"")
        }
    }
    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
}
val generateDevSigningKey by tasks.registering(Exec::class) {
    outputs.file(devSigningKey)
    onlyIf { !devSigningKey.exists() }
    doFirst { devSigningKey.parentFile.mkdirs() }
    val binary = if (System.getProperty("os.name").startsWith("Windows")) "keytool.exe" else "keytool"
    executable = file("${System.getProperty("java.home")}/bin/$binary").absolutePath
    args("-genkeypair", "-alias", "chat-agent-development", "-keyalg", "RSA", "-keysize", "2048",
        "-validity", "3650", "-dname", "CN=Chat Agent Local Development", "-storetype", "PKCS12",
        "-keystore", devSigningKey.absolutePath, "-storepass", "android", "-keypass", "android", "-noprompt")
}
tasks.matching { it.name == "validateSigningDebug" }.configureEach { dependsOn(generateDevSigningKey) }
tasks.matching { it.name == "preReleaseBuild" }.configureEach {
    doFirst {
        check(hasProductionSigning) { "Set the four CHAT_ANDROID_PROD signing variables or use deploy/build-android-release.ps1." }
        check(productionPin.isNotEmpty()) { "Set CHAT_ANDROID_PROD_WIRE_PUBLIC_KEY for the production ChatWire connection." }
    }
}
kotlin {
    compilerOptions { jvmTarget.set(org.jetbrains.kotlin.gradle.dsl.JvmTarget.JVM_17) }
}
dependencies { testImplementation("junit:junit:4.13.2") }
