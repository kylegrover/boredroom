# Build and test on Windows without make. Run from the repo folder:
#   .\build.ps1          build bin\boredroom.exe
#   .\build.ps1 test     run the tests
#   .\build.ps1 check    gofmt, vet and tests, as CI does
param([string]$Task = "build")
$ErrorActionPreference = "Stop"

$name = (Select-String -Path core\app\app.go -Pattern '^const Name = "(.*)"').Matches[0].Groups[1].Value
$module = (Select-String -Path go.mod -Pattern '^module (.*)').Matches[0].Groups[1].Value
$version = ""
try { $version = (git describe --tags --match 'v[0-9]*' 2>$null) -replace '^v', '' } catch {}

function Build {
    $ldflags = "-s -w"
    if ($version) { $ldflags += " -X $module/core/app.Version=$version" }
    $env:CGO_ENABLED = "0"
    go build -trimpath -ldflags $ldflags -o "bin\$name.exe" .\cmd\engine
    if ($LASTEXITCODE) { exit $LASTEXITCODE }
    Write-Host "built bin\$name.exe"
}

switch ($Task) {
    "build" { Build }
    "test"  { go test ./...; exit $LASTEXITCODE }
    "check" {
        $bad = gofmt -l .
        if ($bad) { $bad; Write-Host "run gofmt -w ."; exit 1 }
        go vet ./...; if ($LASTEXITCODE) { exit $LASTEXITCODE }
        go test ./...; exit $LASTEXITCODE
    }
    default { Write-Host "usage: .\build.ps1 [build|test|check]"; exit 2 }
}
