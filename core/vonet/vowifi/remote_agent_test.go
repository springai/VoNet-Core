package vowifi

import (
	"context"
	"testing"

	"github.com/springai/VoNet-Core/core/public/agentproto"
)

type remoteAgentProfileStub struct {
	profile  *agentproto.CardProfile
	commands []*agentproto.AgentCommand
}

func (stub *remoteAgentProfileStub) Execute(
	_ context.Context,
	_ string,
	command *agentproto.AgentCommand,
) (*agentproto.AgentEvent, error) {
	stub.commands = append(stub.commands, command)
	return &agentproto.AgentEvent{Event: &agentproto.AgentEvent_CardProfile{
		CardProfile: stub.profile,
	}}, nil
}

func TestRemoteSIMIdentityMatchesPCSCAdapterRouting(t *testing.T) {
	executor := &remoteAgentProfileStub{profile: &agentproto.CardProfile{
		Iccid: "8944305293606904114", Imsi: "234336570994346", MncLength: 2,
		Smsc: "+447700000999", Spn: "CTExcel", UsimAid: []byte{0xa0, 0x00},
	}}
	adapter, err := NewRemoteSIMAdapter(executor, func(context.Context, string) (RemoteDeviceBinding, error) {
		return RemoteDeviceBinding{AgentID: "agent-1", DeviceID: "Reader-1", ReaderID: "Reader-1"}, nil
	})
	if err != nil {
		t.Fatal(err)
	}

	identity, err := adapter.ReadIdentity(context.Background(), "configured-reader")
	if err != nil {
		t.Fatal(err)
	}
	if identity.IMEI != "" || identity.HomeMCC != "234" || identity.HomeMNC != "33" {
		t.Fatalf("identity=%+v", identity)
	}
}

func TestRemoteSIMIdentityWithoutRotationUsesNoDeviceIMEI(t *testing.T) {
	executor := &remoteAgentProfileStub{profile: &agentproto.CardProfile{
		Iccid: "8944305293606904114", Imsi: "234336570994346", MncLength: 2,
	}}
	adapter, err := NewRemoteSIMAdapter(executor, func(context.Context, string) (RemoteDeviceBinding, error) {
		return RemoteDeviceBinding{AgentID: "agent-1", DeviceID: "Reader-1"}, nil
	})
	if err != nil {
		t.Fatal(err)
	}

	identity, err := adapter.ReadIdentityWithoutRotation(context.Background(), "configured-reader")
	if err != nil {
		t.Fatal(err)
	}
	if identity.IMEI != "" {
		t.Fatalf("identity=%+v", identity)
	}
}
