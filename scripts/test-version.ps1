$ErrorActionPreference = "Stop"

$repository = Split-Path -Parent $PSScriptRoot
$temporaryRoot = [System.IO.Path]::GetFullPath([System.IO.Path]::GetTempPath())
$temporary = Join-Path $temporaryRoot "darkws-version-$([Guid]::NewGuid().ToString("N"))"

function Assert-VersionCheckFails([string]$Reason, [string]$ExpectedVersion) {
  try {
    & "$PSScriptRoot/check-version.ps1" -Repository $temporary -ExpectedVersion $ExpectedVersion | Out-Null
  } catch {
    return
  }
  throw "Version check accepted $Reason"
}

try {
    New-Item -ItemType Directory -Path (Join-Path $temporary "packages/darkws") -Force | Out-Null
    Copy-Item (Join-Path $repository "version.json") $temporary
    New-Item -ItemType Directory -Path (Join-Path $temporary "go") | Out-Null
    $modulePath = Join-Path $temporary "go/go.mod"
    Copy-Item (Join-Path $repository "go/go.mod") $modulePath
    Copy-Item (Join-Path $repository "protocol") $temporary -Recurse
    Copy-Item (Join-Path $repository "Directory.Build.props") $temporary
    Copy-Item (Join-Path $repository "packages/darkws/package.json") (Join-Path $temporary "packages/darkws")
    Copy-Item (Join-Path $repository "packages/darkws/package-lock.json") (Join-Path $temporary "packages/darkws")

    $version = & (Join-Path $PSScriptRoot "check-version.ps1") -Repository $temporary
    if ($version -notmatch '^\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?$') {
        throw "Unexpected initial version: $version"
    }

    "module github.com/Bobsans/DarkWS/go" | Set-Content -LiteralPath $modulePath
    & (Join-Path $PSScriptRoot "set-version.ps1") -Repository $temporary -Version "1.2.3-rc.1" | Out-Null
    $updated = & (Join-Path $PSScriptRoot "check-version.ps1") `
        -Repository $temporary `
        -ExpectedVersion "v1.2.3-rc.1"
    if ($updated -ne "1.2.3-rc.1") { throw "Version update failed: $updated" }
    Assert-VersionCheckFails "a different release tag" "v1.2.3-rc.2"
    Assert-VersionCheckFails "a case mismatch in a prerelease tag" "v1.2.3-RC.1"

    $manifestPath = Join-Path $temporary "version.json"
    $manifest = Get-Content -Raw -LiteralPath $manifestPath | ConvertFrom-Json -AsHashtable
    $original = Get-Content -Raw -LiteralPath (Join-Path $repository "version.json") | ConvertFrom-Json -AsHashtable
    foreach ($key in "protocol", "redisProtocol") {
        if ($manifest[$key] -cne $original[$key]) { throw "Release update changed $key" }
    }

    foreach ($change in @(
        @{ Key = "version"; Value = "1.2.4" },
        @{ Key = "protocol"; Value = "1.0.0" },
        @{ Key = "redisProtocol"; Value = 1 },
        @{ Key = "protocol"; Value = "99.0" },
        @{ Key = "redisProtocol"; Value = "99.0" }
    )) {
        $changed = $manifest.Clone()
        $changed[$change.Key] = $change.Value
        $changed | ConvertTo-Json | Set-Content -LiteralPath $manifestPath
        Assert-VersionCheckFails "inconsistent $($change.Key)"
    }

    $manifest.version = "2.0.0"
    $manifest | ConvertTo-Json | Set-Content -LiteralPath $manifestPath
    "module github.com/Bobsans/DarkWS/go/v2" | Set-Content -LiteralPath $modulePath
    & "$PSScriptRoot/set-version.ps1" -Repository $temporary | Out-Null
    & "$PSScriptRoot/check-version.ps1" -Repository $temporary -ExpectedVersion "2.0.0" | Out-Null
    "module github.com/Bobsans/DarkWS/go/v3" | Set-Content -LiteralPath $modulePath
    Assert-VersionCheckFails "an incompatible Go module path"
    "module github.com/Bobsans/DarkWS/go/v2" | Set-Content -LiteralPath $modulePath

    $invalidRejected = $false
    try {
        & (Join-Path $PSScriptRoot "set-version.ps1") -Repository $temporary -Version "latest"
    } catch {
        $invalidRejected = $true
    }
    if (-not $invalidRejected) { throw "Invalid version was accepted" }

    # A stale lockfile must fail even when the manifests agree.
    $lockPath = Join-Path $temporary "packages/darkws/package-lock.json"
    $lock = Get-Content -Raw -LiteralPath $lockPath | ConvertFrom-Json -AsHashtable
    $lock.version = "1.0.0"
    $lock | ConvertTo-Json -Depth 100 | Set-Content -LiteralPath $lockPath
    Assert-VersionCheckFails "a stale package-lock.json"

    Write-Output "Version tests passed"
} finally {
    if (Test-Path -LiteralPath $temporary) {
        $resolved = [System.IO.Path]::GetFullPath($temporary)
        if (-not $resolved.StartsWith($temporaryRoot, [StringComparison]::OrdinalIgnoreCase)) {
            throw "Temporary path is outside the temporary directory: $resolved"
        }
        Remove-Item -LiteralPath $temporary -Recurse
    }
}
