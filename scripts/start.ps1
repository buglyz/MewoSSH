# Restore the checked-in Go module and launch the same native app as the installer.
$ErrorActionPreference = 'Stop'
$previousCGO = $env:CGO_ENABLED
Push-Location (Split-Path -Parent $PSScriptRoot)
try {
    $env:CGO_ENABLED = '0'
    go mod download
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
    go run -tags=mygo_nowebview ./cmd/mewossh @args
    exit $LASTEXITCODE
}
finally {
    Pop-Location
    $env:CGO_ENABLED = $previousCGO
}
