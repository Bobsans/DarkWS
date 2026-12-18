param(
  [string]$Repository = (Split-Path -Parent $PSScriptRoot),
  [string]$Version
)

$ErrorActionPreference = "Stop"

$manifest = Get-Content -Raw -LiteralPath (Join-Path $Repository "version.json") | ConvertFrom-Json -AsHashtable
if ($PSBoundParameters.ContainsKey("Version")) {
  $manifest.version = $Version
}

# Release tags omit build metadata. Numeric identifiers cannot have leading zeros.
$number = '(?:0|[1-9][0-9]*)'
$identifier = "(?:$number|[0-9]*[A-Za-z-][0-9A-Za-z-]*)"
if ($manifest.version -isnot [string] -or
    $manifest.version -cnotmatch "\A$number\.$number\.$number(?:-$identifier(?:\.$identifier)*)?\z") {
  throw "Expected a SemVer release without build metadata in version.json"
}
# Go derives the full release from the git tag. Only the major belongs in go.mod.
$major = $manifest.version.Split('.')[0]
$module = "github.com/Bobsans/DarkWS/go"
if ($major -notin "0", "1") { $module += "/v$major" }
$goMod = Get-Content -LiteralPath (Join-Path $Repository "go/go.mod")
if ($goMod -cnotcontains "module $module") {
  throw "Update go/go.mod and Go imports to $module before changing the release major"
}

# Validate the wire contracts before set-version touches any package.
foreach ($key in "protocol", "redisProtocol") {
  $wireVersion = $manifest[$key]
  if ($wireVersion -isnot [string] -or $wireVersion -cnotmatch "\A[1-9][0-9]*\.$number\z") {
    throw "Expected a major.minor string for $key in version.json"
  }
  $name = if ($key -eq "protocol") { "WebSocket" } else { "Redis" }
  $file = $name.ToLowerInvariant()
  $spec = Join-Path $Repository "protocol/$file.md"
  $vectors = Join-Path $Repository "protocol/test-vectors/$file.json"
  $heading = Get-Content -LiteralPath $spec -TotalCount 1
  $cases = Get-Content -Raw -LiteralPath $vectors | ConvertFrom-Json -AsHashtable
  if ($heading -cne "# DarkWS $name Protocol $wireVersion" -or
      $cases.version -isnot [string] -or $cases.version -cne $wireVersion) {
    throw "$name specification and test vectors must match version.json ($wireVersion)"
  }
}
return $manifest
