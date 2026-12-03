[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)]
    [string]$CoreExecutable,

    [Parameter(Mandatory = $true)]
    [string]$LauncherExecutable,

    [Parameter(Mandatory = $true)]
    [string]$OutputArchive,

    [string]$TerminalArchive
)

$ErrorActionPreference = 'Stop'
$terminalVersion = '1.25.3131.0'
$terminalAsset = "Microsoft.WindowsTerminal_${terminalVersion}_x64.zip"
$terminalUrl = "https://github.com/microsoft/terminal/releases/download/v$terminalVersion/$terminalAsset"
$expectedSha256 = '273D6F1502ECA1B5BD95C43F5D4D7EC72CC503DF340102F8659717E5BEAD3437'
$repoRoot = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '..')).Path
$corePath = (Resolve-Path -LiteralPath $CoreExecutable).Path
$launcherPath = (Resolve-Path -LiteralPath $LauncherExecutable).Path
$outputPath = [IO.Path]::GetFullPath($OutputArchive)

if (Test-Path -LiteralPath $outputPath) {
    throw "Refusing to overwrite portable distribution: $outputPath"
}

$outputDriveName = ([IO.Path]::GetPathRoot($outputPath)).TrimEnd('\').TrimEnd(':')
$tempDriveName = ([IO.Path]::GetPathRoot([IO.Path]::GetTempPath())).TrimEnd('\').TrimEnd(':')
foreach ($driveName in (@($outputDriveName, $tempDriveName) | Select-Object -Unique)) {
    $drive = Get-PSDrive -Name $driveName -PSProvider FileSystem -ErrorAction Stop
    if ($drive.Free -lt 5GB) {
        throw "At least 5 GB of free space is required on drive $driveName."
    }
}

$tempRoot = [IO.Path]::GetFullPath([IO.Path]::GetTempPath())
$workPath = [IO.Path]::GetFullPath((Join-Path $tempRoot ("prnl-portable-package-" + [guid]::NewGuid().ToString('N'))))
if (-not $workPath.StartsWith($tempRoot, [StringComparison]::OrdinalIgnoreCase) -or $workPath.TrimEnd('\') -eq $tempRoot.TrimEnd('\')) {
    throw 'The task-owned temporary path is outside the system temporary directory.'
}
if (Test-Path -LiteralPath $workPath) {
    throw 'The task-owned temporary directory unexpectedly already exists.'
}
$createdOutput = $false
New-Item -ItemType Directory -Path $workPath | Out-Null

try {
    if ([string]::IsNullOrWhiteSpace($TerminalArchive)) {
        $sourceArchive = Join-Path $workPath $terminalAsset
        Invoke-WebRequest -Uri $terminalUrl -OutFile $sourceArchive
    } else {
        $sourceArchive = (Resolve-Path -LiteralPath $TerminalArchive).Path
    }

    $actualSha256 = (Get-FileHash -Algorithm SHA256 -LiteralPath $sourceArchive).Hash
    if ($actualSha256 -ne $expectedSha256) {
        throw "Windows Terminal archive SHA-256 mismatch: $actualSha256"
    }

    $extractPath = Join-Path $workPath 'extracted'
    $stagePath = Join-Path $workPath 'PRNL-connect'
    Expand-Archive -LiteralPath $sourceArchive -DestinationPath $extractPath
    $terminalSource = Join-Path $extractPath "terminal-$terminalVersion"
    foreach ($required in @('wt.exe', 'WindowsTerminal.exe', 'NOTICE.html')) {
        if (-not (Test-Path -LiteralPath (Join-Path $terminalSource $required) -PathType Leaf)) {
            throw "The verified Windows Terminal archive is missing $required."
        }
    }

    $terminalDestination = Join-Path $stagePath 'terminal'
    New-Item -ItemType Directory -Path $terminalDestination -Force | Out-Null
    Copy-Item -LiteralPath $corePath -Destination (Join-Path $stagePath 'pornaul.exe')
    Copy-Item -LiteralPath $launcherPath -Destination (Join-Path $stagePath 'PRNL.exe')
    Get-ChildItem -LiteralPath $terminalSource -Force | Copy-Item -Destination $terminalDestination -Recurse
    New-Item -ItemType File -Path (Join-Path $terminalDestination '.portable') | Out-Null

    Copy-Item -LiteralPath (Join-Path $repoRoot 'THIRD_PARTY_NOTICES.md') -Destination $stagePath
    Copy-Item -LiteralPath (Join-Path $repoRoot 'LICENSES') -Destination $stagePath -Recurse
    $readme = @'
PRNL Connect v0.5.14.2.3 Windows portable kit

Double-click PRNL.exe to open the interactive startup wizard in Windows Terminal.
The launcher uses an available wt.exe or the bundled portable copy in terminal\.

Run pornaul.exe directly for Automation CLI, daemon, headless, JSON, redirected,
and scripted operation. The launcher also forwards explicit arguments directly
to the adjacent Core executable.

Keep this folder writable when using the bundled terminal. Its .portable marker
stores Windows Terminal settings and runtime state in terminal\settings\.
No terminal is downloaded or installed during ordinary application startup.

Microsoft Windows Terminal and third-party notice/license information are in
terminal\NOTICE.html, LICENSES\, and THIRD_PARTY_NOTICES.md.
'@
    [IO.File]::WriteAllText((Join-Path $stagePath 'README.txt'), $readme, [Text.UTF8Encoding]::new($false))

    $outputParent = Split-Path -Parent $outputPath
    if (-not (Test-Path -LiteralPath $outputParent -PathType Container)) {
        New-Item -ItemType Directory -Path $outputParent -Force | Out-Null
    }
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    $temporaryArchive = Join-Path $workPath 'PRNL-connect-windows-portable.zip'
    [IO.Compression.ZipFile]::CreateFromDirectory(
        $stagePath,
        $temporaryArchive,
        [IO.Compression.CompressionLevel]::Optimal,
        $false
    )

    $package = [IO.Compression.ZipFile]::OpenRead($temporaryArchive)
    try {
        $entries = @($package.Entries | ForEach-Object FullName)
        foreach ($requiredEntry in @('PRNL.exe', 'pornaul.exe', 'terminal/.portable', 'terminal/wt.exe', 'terminal/WindowsTerminal.exe', 'terminal/NOTICE.html', 'THIRD_PARTY_NOTICES.md')) {
            if ($requiredEntry -notin $entries) {
                throw "Portable ZIP validation failed: $requiredEntry is missing."
            }
        }
    } finally {
        $package.Dispose()
    }

    [IO.File]::Move($temporaryArchive, $outputPath)
    $createdOutput = $true
    $file = Get-Item -LiteralPath $outputPath
    $hash = (Get-FileHash -Algorithm SHA256 -LiteralPath $outputPath).Hash
    [pscustomobject]@{ Path = $file.FullName; Bytes = $file.Length; SHA256 = $hash } | Format-List
} catch {
    if ($createdOutput -and (Test-Path -LiteralPath $outputPath)) {
        Remove-Item -LiteralPath $outputPath -Force
    }
    throw
} finally {
    if (Test-Path -LiteralPath $workPath) {
        Remove-Item -LiteralPath $workPath -Recurse -Force
    }
}
