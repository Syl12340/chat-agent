[CmdletBinding()]
param(
    [ValidateRange(1, 2100000000)][int]$VersionCode,
    [ValidatePattern('^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z]+(\.[0-9A-Za-z]+)*)?$')][string]$VersionName,
    [string]$SigningDirectory = (Join-Path $env:LOCALAPPDATA 'ChatAgent\production')
)

$ErrorActionPreference = 'Stop'
if (!$VersionCode -or !$VersionName) { throw 'Set -VersionCode and -VersionName for the production release.' }
$repository = Split-Path -Parent $PSScriptRoot
& npm --prefix (Join-Path $repository 'frontend') run check
if ($LASTEXITCODE -ne 0) { throw 'Frontend bundle verification failed.' }
$keystore = Join-Path $SigningDirectory 'signing.p12'
$pin = Join-Path $SigningDirectory 'chatwire-public.pem'
$passwordFile = Join-Path $SigningDirectory 'signing-password.dpapi'
foreach ($path in @($keystore, $pin, $passwordFile)) {
    if (!(Test-Path -LiteralPath $path -PathType Leaf)) { throw "Missing production credential file: $path" }
}
$securePassword = ConvertTo-SecureString (Get-Content -Raw -LiteralPath $passwordFile).Trim()
$credential = [System.Management.Automation.PSCredential]::new('release-signing', $securePassword)
$password = $credential.GetNetworkCredential().Password
$settings = @{
    CHAT_ANDROID_PROD_KEYSTORE = $keystore
    CHAT_ANDROID_PROD_STORE_PASSWORD = $password
    CHAT_ANDROID_PROD_KEY_ALIAS = 'chat-agent-production'
    CHAT_ANDROID_PROD_KEY_PASSWORD = $password
    CHAT_ANDROID_PROD_WIRE_PUBLIC_KEY = $pin
    ORG_GRADLE_PROJECT_chatVersionCode = [string]$VersionCode
    ORG_GRADLE_PROJECT_chatVersionName = $VersionName
}
# Android Studio installs the SDK here even when the shell has no SDK variables.
# Use the build process only and leave project or user overrides untouched.
$localSdk = Join-Path $env:LOCALAPPDATA 'Android\Sdk'
if (!$env:ANDROID_HOME -and !$env:ANDROID_SDK_ROOT -and
    !(Test-Path -LiteralPath (Join-Path $repository 'android\local.properties')) -and
    (Test-Path -LiteralPath (Join-Path $localSdk 'platforms') -PathType Container)) {
    $settings['ANDROID_HOME'] = $localSdk
}
$previous = @{}
foreach ($key in $settings.Keys) { $previous[$key] = [Environment]::GetEnvironmentVariable($key, 'Process') }
try {
    foreach ($key in $settings.Keys) { [Environment]::SetEnvironmentVariable($key, $settings[$key], 'Process') }
    & (Join-Path $repository 'android\gradlew.bat') -p (Join-Path $repository 'android') :app:assembleRelease --offline --no-daemon --no-configuration-cache
    if ($LASTEXITCODE -ne 0) { throw 'Android production build failed.' }
    $bin = Join-Path $repository 'bin'
    New-Item -ItemType Directory -Force -Path $bin | Out-Null
    $output = Join-Path $bin 'chat-agent-android-release.apk'
    Copy-Item -LiteralPath (Join-Path $repository 'android\app\build\outputs\apk\release\app-release.apk') -Destination $output
    Write-Output $output
} finally {
    foreach ($key in $settings.Keys) { [Environment]::SetEnvironmentVariable($key, $previous[$key], 'Process') }
    $securePassword.Dispose()
}
