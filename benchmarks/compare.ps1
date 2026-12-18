param(
  [switch]$Quick,
  [switch]$NoRestore
)

$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $PSScriptRoot
$project = "benchmarks/DarkWS.Benchmarks/DarkWS.Benchmarks.csproj"

Push-Location $root
try {
  $build = @("build", $project, "-c", "Release")
  if ($NoRestore) { $build += "--no-restore" }
  & dotnet @build | Out-Host
  if ($LASTEXITCODE) { throw "Benchmark build failed" }

  $flags = @()
  if ($Quick) { $flags += "--quick" }
  # Avoid recompiling hot .NET methods halfway through the matrix.
  $previousTiering = $env:DOTNET_TieredCompilation
  try {
    $env:DOTNET_TieredCompilation = "0"
    $net = @(dotnet run --no-build --project $project -c Release -- @flags)
    if ($LASTEXITCODE) { throw ".NET benchmark failed" }
  } finally { $env:DOTNET_TieredCompilation = $previousTiering }
  Push-Location "go"
  try {
    $go = @(go run -mod=readonly ./internal/bench @flags)
    if ($LASTEXITCODE) { throw "Go benchmark failed" }
  } finally { Pop-Location }

  if ($net[0] -notmatch "^# .+; (samples=.+)$") { throw "Missing .NET benchmark metadata" }
  $parameters = $Matches[1]
  if (-not $go[0].EndsWith("; $parameters") -or $net[1] -ne $go[1]) {
    throw "Runtime workload or format mismatch"
  }
  $expected = if ($Quick) { 4 } else { 10 }
  if ($net.Count -ne $expected + 2 -or $go.Count -ne $net.Count) { throw "Missing scenarios" }
  $rows = foreach ($i in 2..($net.Count - 1)) {
    $a = $net[$i].Split(",")
    $b = $go[$i].Split(",")
    if ($a.Count -ne 4 -or $b.Count -ne 4 -or $a[0] -ne $b[0] -or $a[1] -ne $b[1]) {
      throw "Scenario mismatch at row $i"
    }
    $a[0], $a[1], $a[2], $b[2], $a[3], $b[3] -join ","
  }
  Write-Output "# DOTNET_TieredCompilation=0"
  Write-Output $net[0]
  Write-Output $go[0]
  Write-Output "scenario,recipients,dotnet_ms,go_ms,dotnet_bytes,go_bytes"
  Write-Output $rows
} finally {
  Pop-Location
}
