param(
    [Parameter(Mandatory)]
    [ValidateSet('hub', 'runner')]
    [string]$Role,
    [string]$Listen = '0.0.0.0:8080',
    [string]$TlsCert,
    [string]$TlsKey,
    [switch]$SecureCookie,
    [string]$HubUrl = 'http://127.0.0.1:8080',
    [string]$Name = $env:COMPUTERNAME,
    [string]$Pool,
    [string]$DeviceModel,
    [string]$CAFile,
    [string]$EnrollmentTokenFile
)

$ErrorActionPreference = 'Stop'
$identity = [Security.Principal.WindowsIdentity]::GetCurrent()
$principal = [Security.Principal.WindowsPrincipal]::new($identity)
if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    throw 'Run this installer from an elevated PowerShell.'
}

function Enable-HubLanAccess([string]$HubDirectory) {
    $config = Get-Content -LiteralPath (Join-Path $HubDirectory 'config.json') -Raw | ConvertFrom-Json
    if ($config.listen -notmatch '^(.*):([0-9]+)$') { return }
    $address = $Matches[1].Trim('[', ']')
    $port = [int]$Matches[2]
    $ip = $null
    if ($port -eq 0 -or $address -eq 'localhost' -or
        ([Net.IPAddress]::TryParse($address, [ref]$ip) -and [Net.IPAddress]::IsLoopback($ip))) {
        return
    }
    $rule = @{
        Name = 'DeviceAVG-Hub-LAN'
        Direction = 'Inbound'
        Action = 'Allow'
        Enabled = 'True'
        Profile = 'Any'
        Protocol = 'TCP'
        Program = (Join-Path $HubDirectory 'deviceavg-hub.exe')
        LocalPort = $port
        RemoteAddress = 'LocalSubnet'
    }
    if (Get-NetFirewallRule -Name $rule.Name -ErrorAction SilentlyContinue) {
        Set-NetFirewallRule @rule | Out-Null
    } else {
        New-NetFirewallRule @rule -DisplayName 'DeviceAVG Hub (LAN)' | Out-Null
    }
}

$repository = '@DEVICEAVG_REPOSITORY@'
$tag = '@DEVICEAVG_TAG@'
$version = '@DEVICEAVG_VERSION@'
$publicKey = '@DEVICEAVG_PUBLIC_KEY@'
if ($repository -like '*@*') {
    throw 'Use the generated install.ps1 asset from a DeviceAVG GitHub Release.'
}
$suffix = ''
if ($tag -eq 'latest') { $suffix = "-$version" }

$machine = (Get-CimInstance -ClassName Win32_Processor -Property Architecture | Select-Object -First 1).Architecture
switch ($machine) {
    9 {
        $arch = 'amd64'
        $digest = '@DEVICEAVG_UPDATER_AMD64@'
    }
    12 {
        $arch = 'arm64'
        $digest = '@DEVICEAVG_UPDATER_ARM64@'
    }
    default { throw 'DeviceAVG requires Windows amd64 or arm64.' }
}

$stage = Join-Path ([IO.Path]::GetTempPath()) ('deviceavg-' + [Guid]::NewGuid().ToString('N'))
$null = New-Item -Path $stage -ItemType Directory
$binary = Join-Path $stage 'deviceavg-updater.exe'
$key = Join-Path $stage 'release-public.pem'
$ticketFile = Join-Path $stage 'enrollment-token'
try {
    $origin = "https://github.com/$repository/releases/download/$tag"
    Invoke-WebRequest -UseBasicParsing -Uri "$origin/deviceavg-updater-windows-$arch$suffix.exe" -OutFile $binary -TimeoutSec 180
    if ((Get-FileHash -LiteralPath $binary -Algorithm SHA256).Hash -ne $digest) {
        throw 'The DeviceAVG installer failed checksum verification.'
    }

    $programFiles = $env:ProgramW6432
    if (-not $programFiles) { $programFiles = [Environment]::GetFolderPath('ProgramFiles') }
    $componentDirectory = Join-Path $programFiles "DeviceAVG\$Role"
    $configured = Test-Path -LiteralPath (Join-Path $componentDirectory 'config.json') -PathType Leaf
    if (-not $configured) {
        if ($Role -eq 'hub') {
            if (-not $PSBoundParameters.ContainsKey('Listen') -and -not $TlsCert -and -not $TlsKey -and -not $SecureCookie) {
                $useHttps = Read-Host '启用 HTTPS？[y/N]'
                if (([string]$useHttps).Trim() -in 'y', 'yes') {
                    $Listen = Read-Host '监听地址 [0.0.0.0:8443]'
                    if (-not $Listen) { $Listen = '0.0.0.0:8443' }
                    $TlsCert = Read-Host 'HTTPS 证书 PEM 文件'
                    $TlsKey = Read-Host 'HTTPS 私钥 PEM 文件'
                    if (-not $TlsCert -or -not $TlsKey) { throw 'Provide both HTTPS files.' }
                }
            }
        } else {
            if (-not $PSBoundParameters.ContainsKey('HubUrl')) {
                $HubUrl = Read-Host 'Hub 地址 [http://127.0.0.1:8080]'
                if (-not $HubUrl) { $HubUrl = 'http://127.0.0.1:8080' }
            }
            if (-not $EnrollmentTokenFile) {
                $token = Read-Host 'Runner 接入令牌' -AsSecureString
                $tokenPtr = [Runtime.InteropServices.Marshal]::SecureStringToBSTR($token)
                try {
                    [IO.File]::WriteAllText($ticketFile, [Runtime.InteropServices.Marshal]::PtrToStringBSTR($tokenPtr), [Text.Encoding]::ASCII)
                } finally {
                    [Runtime.InteropServices.Marshal]::ZeroFreeBSTR($tokenPtr)
                    $token.Dispose()
                }
                $EnrollmentTokenFile = $ticketFile
            }
        }
    }

    $installerArgs = @('install', $Role.ToLowerInvariant(), '--repo', $repository, '--tag', $version)
    if ($publicKey) {
        [IO.File]::WriteAllBytes($key, [Convert]::FromBase64String($publicKey))
        $installerArgs += @('--public-key', $key)
    }
    if ($Role -eq 'hub') {
        $installerArgs += @('--listen', $Listen)
        if ($TlsCert) { $installerArgs += @('--tls-cert', $TlsCert) }
        if ($TlsKey) { $installerArgs += @('--tls-key', $TlsKey) }
        if ($SecureCookie) { $installerArgs += '--secure-cookie' }
    } else {
        $installerArgs += @('--hub-url', $HubUrl, '--name', $Name)
        if ($Pool) { $installerArgs += @('--pool', $Pool) }
        if ($DeviceModel) { $installerArgs += @('--device-model', $DeviceModel) }
        if ($CAFile) { $installerArgs += @('--ca-file', $CAFile) }
        if ($EnrollmentTokenFile) { $installerArgs += @('--enrollment-token-file', $EnrollmentTokenFile) }
    }
    & $binary @installerArgs
    if ($LASTEXITCODE -ne 0) {
        throw "DeviceAVG installation failed with exit code $LASTEXITCODE."
    }
    if ($Role -eq 'hub') { Enable-HubLanAccess $componentDirectory }
} finally {
    Remove-Item -LiteralPath $binary, $key, $ticketFile -Force -ErrorAction SilentlyContinue
    Remove-Item -LiteralPath $stage -ErrorAction SilentlyContinue
}
