# claudebox - installation on Windows with one command in PowerShell:
#
#   irm https://github.com/XoDefender/claudebox/releases/latest/download/install.ps1 | iex
#
# GENERATED from setup/install.ps1.tmpl by tools/gen-install-ps1 - edit the template.
# Russian messages are stored as base64 UTF-8: Windows PowerShell 5.1 decodes a
# downloaded script without charset as Latin-1, and Cyrillic would break.
#
# Puts claudebox.exe into %LOCALAPPDATA%\Programs\claudebox (no administrator
# rights), adds the folder to the user PATH and launches claudebox (mode
# selection or menu). Running the command again updates the program.
#
# Variables: CLAUDEBOX_BASE_URL (where builds come from), CLAUDEBOX_BINARY
# (install a ready file), CLAUDEBOX_NO_SETUP=1 (install only).
& {
    $ErrorActionPreference = 'Stop'
    function T([string]$b64) { [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($b64)) }
    function Fail([string]$msg) { Write-Host ([char]0x2717 + ' ' + $msg) -ForegroundColor Red; throw 'claudebox' }

    $base = 'https://github.com/XoDefender/claudebox/releases/latest/download'
    if ($env:CLAUDEBOX_BASE_URL) { $base = $env:CLAUDEBOX_BASE_URL }
    $arch = 'amd64'
    if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64' -or $env:PROCESSOR_ARCHITEW6432 -eq 'ARM64') { $arch = 'arm64' }
    $asset = "claudebox-windows-$arch.exe.gz"
    $dir = Join-Path $env:LOCALAPPDATA 'Programs\claudebox'
    New-Item -ItemType Directory -Force -Path $dir | Out-Null
    $exe = Join-Path $dir 'claudebox.exe'
    $tmp = Join-Path $env:TEMP ('claudebox-' + [guid]::NewGuid().ToString() + '.exe')
    try { [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12 } catch {}

    if ($env:CLAUDEBOX_BINARY) {
        Copy-Item -Force $env:CLAUDEBOX_BINARY $tmp
    } else {
        Write-Host ((T '0KHQutCw0YfQuNCy0LDRjiBjbGF1ZGVib3gg0LTQu9GPIFdpbmRvd3M=') + " ($arch)... " + (T '0L7QutC+0LvQviAzINCc0JEsINC90LAg0LzQtdC00LvQtdC90L3QvtC8INC40L3RgtC10YDQvdC10YLQtSDigJQg0L/QsNGA0YMg0LzQuNC90YPRgg=='))
        # No progress bar: in Windows PowerShell 5.1 it slows the download many times over.
        $ProgressPreference = 'SilentlyContinue'
        $gz = $tmp + '.gz'
        try { Invoke-WebRequest -UseBasicParsing -Uri "$base/$asset" -OutFile $gz } catch { Fail (T '0J3QtSDRg9C00LDQu9C+0YHRjCDRgdC60LDRh9Cw0YLRjCBjbGF1ZGVib3gg4oCUINC/0YDQvtCy0LXRgNGMINC40L3RgtC10YDQvdC10YIg0Lgg0L/QvtCy0YLQvtGA0Lgg0LrQvtC80LDQvdC00YMu') }
        try { $sums = Invoke-WebRequest -UseBasicParsing -Uri "$base/SHA256SUMS" } catch { Fail (T '0J3QtSDRg9C00LDQu9C+0YHRjCDRgdC60LDRh9Cw0YLRjCDQutC+0L3RgtGA0L7Qu9GM0L3Ri9C1INGB0YPQvNC80Ysg4oCUINC/0L7QstGC0L7RgNC4INC60L7QvNCw0L3QtNGDLg==') }
        $text = $sums.Content
        if ($text -is [byte[]]) { $text = [Text.Encoding]::ASCII.GetString($text) }
        $want = ''
        foreach ($l in ($text -split "`n")) {
            $f = $l.Trim() -split '\s+'
            if ($f.Count -ge 2 -and ($f[1] -eq $asset -or $f[1] -eq ('*' + $asset))) { $want = $f[0].ToLower() }
        }
        $got = (Get-FileHash -Algorithm SHA256 -Path $gz).Hash.ToLower()
        if (-not $want -or $want -ne $got) { Remove-Item -Force $gz; Fail (T '0KHQutCw0YfQsNC90L3QsNGPINC/0YDQvtCz0YDQsNC80LzQsCDQvdC1INGB0L7QstC/0LDQu9CwINGBINC60L7QvdGC0YDQvtC70YzQvdC+0Lkg0YHRg9C80LzQvtC5IOKAlCDQv9C+0LLRgtC+0YDQuCDQutC+0LzQsNC90LTRgy4=') }
        try {
            $in = [IO.File]::OpenRead($gz)
            try {
                $unz = New-Object IO.Compression.GzipStream($in, [IO.Compression.CompressionMode]::Decompress)
                $out = [IO.File]::Create($tmp)
                try { $unz.CopyTo($out) } finally { $out.Dispose(); $unz.Dispose() }
            } finally { $in.Dispose() }
        } catch { Fail (T '0KHQutCw0YfQsNC90L3QsNGPINC/0YDQvtCz0YDQsNC80LzQsCDQvdC1INGA0LDRgdC/0LDQutC+0LLQsNC70LDRgdGMIOKAlCDQv9C+0LLRgtC+0YDQuCDQutC+0LzQsNC90LTRgy4=') }
        Remove-Item -Force $gz
    }
    try { Move-Item -Force $tmp $exe } catch { Fail (T '0J3QtSDRg9C00LDQu9C+0YHRjCDQt9Cw0LzQtdC90LjRgtGMIGNsYXVkZWJveC5leGUg4oCUINC30LDQutGA0L7QuSDQvtC60L3QsCwg0LPQtNC1INC+0L0g0LfQsNC/0YPRidC10L0sINC4INC/0L7QstGC0L7RgNC4INC60L7QvNCw0L3QtNGDLg==') }

    $userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
    if (-not $userPath) { $userPath = '' }
    if (-not (($userPath -split ';') -contains $dir)) {
        $newPath = if ($userPath) { $userPath.TrimEnd(';') + ';' + $dir } else { $dir }
        [Environment]::SetEnvironmentVariable('Path', $newPath, 'User')
    }
    if (-not (($env:Path -split ';') -contains $dir)) { $env:Path = $env:Path.TrimEnd(';') + ';' + $dir }

    $ver = (& $exe version) -replace '^claudebox ', ''
    Write-Host ([char]0x2713 + ' ' + (T 'Y2xhdWRlYm94INGD0YHRgtCw0L3QvtCy0LvQtdC9Og==') + " $ver, $exe") -ForegroundColor Green
    if ($env:CLAUDEBOX_NO_SETUP -eq '1') { return }
    Write-Host ''
    & $exe
}
