# Installs (or updates) whatscli on Windows from the latest GitHub release.
#
#   irm https://raw.githubusercontent.com/nassifdu/whatscli/miasma-and-fixes/install.ps1 | iex
#
# It goes to %LOCALAPPDATA%\Programs\whatscli, which is added to your PATH.
# No administrator rights needed. Run it again to update.

$ErrorActionPreference = 'Stop'
$repo = if ($env:WHATSCLI_REPO) { $env:WHATSCLI_REPO } else { 'nassifdu/whatscli' }
$dir = Join-Path $env:LOCALAPPDATA 'Programs\whatscli'

if ([Environment]::Is64BitOperatingSystem -eq $false -or $env:PROCESSOR_ARCHITECTURE -eq 'ARM64') {
    Write-Warning 'There is only a 64-bit Intel/AMD build; on ARM Windows it runs under emulation.'
}

$url = "https://github.com/$repo/releases/latest/download/whatscli-windows-amd64.zip"
$zip = Join-Path ([IO.Path]::GetTempPath()) 'whatscli-windows-amd64.zip'
Write-Host "Downloading $url"
Invoke-WebRequest -Uri $url -OutFile $zip -UseBasicParsing

New-Item -ItemType Directory -Force -Path $dir | Out-Null
Expand-Archive -Path $zip -DestinationPath $dir -Force
Remove-Item $zip
$exe = Join-Path $dir 'whatscli.exe'
Write-Host "Installed $(& $exe --version) to $exe"

# add the folder to the user PATH once
$userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
if (-not (($userPath -split ';') -contains $dir)) {
    [Environment]::SetEnvironmentVariable('Path', ($userPath.TrimEnd(';') + ";$dir").TrimStart(';'), 'User')
    $env:Path += ";$dir"
    Write-Host "Added $dir to your PATH (new terminals pick it up)."
}

if (-not (Get-Command ffplay -ErrorAction SilentlyContinue) -and -not (Get-Command mpv -ErrorAction SilentlyContinue)) {
    Write-Host ''
    Write-Host 'Optional: install ffmpeg to play voice notes and draw stickers:  winget install ffmpeg'
}

Write-Host ''
Write-Host "Run 'whatscli' in Windows Terminal and scan the QR code with WhatsApp on your phone"
Write-Host '(Settings > Linked devices > Link a device).'
