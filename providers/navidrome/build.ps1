param(
  [string]$Version = "1.0.0",
  [string]$OutputDir = ""
)

$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $MyInvocation.MyCommand.Path
$repo = (Resolve-Path (Join-Path $root "../..")).Path
if ([string]::IsNullOrWhiteSpace($OutputDir)) {
  $OutputDir = Join-Path $repo "dist/providers"
}
New-Item -ItemType Directory -Force -Path $OutputDir | Out-Null

$targets = @(
  @{ Platform = "windows/amd64"; GOOS = "windows"; GOARCH = "amd64"; Name = "navidrome-windows-amd64.exe" },
  @{ Platform = "windows/arm64"; GOOS = "windows"; GOARCH = "arm64"; Name = "navidrome-windows-arm64.exe" },
  @{ Platform = "linux/amd64"; GOOS = "linux"; GOARCH = "amd64"; Name = "navidrome-linux-amd64" },
  @{ Platform = "linux/arm64"; GOOS = "linux"; GOARCH = "arm64"; Name = "navidrome-linux-arm64" }
)

$buildDir = Join-Path ([System.IO.Path]::GetTempPath()) ("tagflow-navidrome-build-" + [guid]::NewGuid().ToString("N"))
$binDir = Join-Path $buildDir "bin"
New-Item -ItemType Directory -Force -Path $binDir | Out-Null

try {
  Push-Location $root
  try {
    foreach ($target in $targets) {
      $outPath = Join-Path $binDir $target.Name
      $env:CGO_ENABLED = "0"
      $env:GOOS = $target.GOOS
      $env:GOARCH = $target.GOARCH
      & go build -trimpath -ldflags "-s -w" -o $outPath .
      if ($LASTEXITCODE -ne 0) { throw "build failed for $($target.GOOS)/$($target.GOARCH)" }
    }
  } finally {
    Pop-Location
    Remove-Item Env:CGO_ENABLED -ErrorAction SilentlyContinue
    Remove-Item Env:GOOS -ErrorAction SilentlyContinue
    Remove-Item Env:GOARCH -ErrorAction SilentlyContinue
  }

  $manifestPath = Join-Path $root "manifest.template.json"
  $manifest = Get-Content -LiteralPath $manifestPath -Raw -Encoding UTF8 | ConvertFrom-Json
  $manifest.version = $Version
  foreach ($target in $targets) {
    $outPath = Join-Path $binDir $target.Name
    $hash = (Get-FileHash -LiteralPath $outPath -Algorithm SHA256).Hash.ToLowerInvariant()
    $manifest.executables.PSObject.Properties[$target.Platform].Value.sha256 = $hash
  }
  $manifestJSON = $manifest | ConvertTo-Json -Depth 20
  [System.IO.File]::WriteAllText((Join-Path $buildDir "manifest.json"), $manifestJSON, [System.Text.UTF8Encoding]::new($false))

  $zipPath = Join-Path $OutputDir ("navidrome-provider-" + $Version + ".zip")
  if (Test-Path -LiteralPath $zipPath) { Remove-Item -LiteralPath $zipPath -Force }
  Compress-Archive -Path (Join-Path $buildDir "*") -DestinationPath $zipPath -CompressionLevel Optimal
  Write-Output $zipPath
} finally {
  if (Test-Path -LiteralPath $buildDir) { Remove-Item -LiteralPath $buildDir -Recurse -Force }
}
