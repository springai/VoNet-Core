# VoNet-Core

Shared core implementation for VoNet and VoNet-Agent.

## Layout

- `core/public`: shared protocol, device, modem, PC/SC, QMI, storage and utility packages.
- `core/vonet`: VoNet management server and VoWiFi implementation.
- `core/vonet-agent`: local hardware connector, enrollment and environment checks.
- `proto/agent/v1`: the canonical Agent gRPC contract.
- `docs/`: merged development history, upstream sync notes and update notes.

## Generate protocol code

```powershell
./scripts/generate-proto.ps1
```

## Test

```powershell
go test ./...
go vet ./...
```

VoNet and VoNet-Agent consume tagged Core releases through
`github.com/springai/VoNet-Core`.
