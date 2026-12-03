$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $PSScriptRoot
Push-Location $root
try {
    protoc --go_out=. --go-grpc_out=. `
        --go_opt=module=github.com/springai/VoNet-Core `
        --go-grpc_opt=module=github.com/springai/VoNet-Core `
        proto/agent/v1/agent.proto
}
finally {
    Pop-Location
}
