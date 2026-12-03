package connector

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/springai/VoNet-Core/core/public/agentproto"
	"github.com/springai/VoNet-Core/core/vonet-agent/agentconfig"
	"github.com/springai/VoNet-Core/core/vonet-agent/enroll"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
)

type CommandHandler interface {
	Handle(context.Context, *agentproto.AgentCommand) (*agentproto.AgentEvent, error)
}

type ProgressCommandHandler interface {
	HandleWithProgress(context.Context, *agentproto.AgentCommand, func(*agentproto.AgentEvent)) (*agentproto.AgentEvent, error)
}

type Connector struct {
	Logger     *slog.Logger
	Handler    CommandHandler
	Version    string
	InstanceID uint64
	Status     *StatusStore
}

func (connector *Connector) Run(ctx context.Context, config agentconfig.Config) (runErr error) {
	if connector.Status != nil {
		connector.Status.begin(config.GRPCTarget, config.AgentID, connector.Version, connector.InstanceID)
		defer func() { connector.Status.finished(runErr) }()
	}
	runContext, cancelRun := context.WithCancel(ctx)
	defer cancelRun()
	if config.ClientCertificatePEM == "" || config.ClientPrivateKeyPEM == "" {
		return errors.New("agent is not enrolled")
	}
	if connector.Handler == nil {
		return errors.New("agent command handler is required")
	}
	tlsConfig, err := enroll.TLSConfig(config)
	if err != nil {
		return err
	}
	target := config.GRPCTarget
	if target == "" {
		return errors.New("enrollment response did not provide a gRPC target")
	}
	connection, err := grpc.NewClient(
		target,
		grpc.WithTransportCredentials(credentials.NewTLS(tlsConfig)),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(8<<20), grpc.MaxCallSendMsgSize(8<<20)),
	)
	if err != nil {
		return fmt.Errorf("connect VoNet gRPC: %w", err)
	}
	defer connection.Close()
	stream, err := agentproto.NewAgentControlClient(connection).Connect(runContext)
	if err != nil {
		return fmt.Errorf("open VoNet agent stream: %w", err)
	}
	outgoing := make(chan *agentproto.AgentEvent, 32)
	var sendWG sync.WaitGroup
	var handlerWG sync.WaitGroup
	var heartbeatWG sync.WaitGroup
	sendWG.Add(1)
	go func() {
		defer sendWG.Done()
		for {
			select {
			case <-runContext.Done():
				return
			case event, ok := <-outgoing:
				if !ok {
					return
				}
				if err := stream.Send(event); err != nil {
					connector.logWarn("send agent event", err)
					return
				}
			}
		}
	}()
	defer func() {
		cancelRun()
		sendWG.Wait()
		handlerWG.Wait()
		heartbeatWG.Wait()
		close(outgoing)
	}()
	if err := stream.Send(&agentproto.AgentEvent{Event: &agentproto.AgentEvent_Hello{
		Hello: &agentproto.AgentHello{
			AgentId:         config.AgentID,
			ProtocolVersion: "agent.v1",
			Capabilities: []string{
				"hardware_snapshot", "device_status", "at", "qmi", "mbim", "network", "pcsc",
				"sim_auth", "sim_pin", "esim", "sms", "ussd", "operator", "cell_lock",
			},
			Version:    connector.Version,
			InstanceId: connector.InstanceID,
		},
	}}); err != nil {
		return fmt.Errorf("send agent hello: %w", err)
	}
	connector.Status.connected()
	heartbeatWG.Add(1)
	go func() {
		defer heartbeatWG.Done()
		connector.sendHeartbeats(runContext, outgoing)
	}()
	for {
		command, err := stream.Recv()
		if err != nil {
			return err
		}
		handlerWG.Add(1)
		go func(command *agentproto.AgentCommand) {
			defer handlerWG.Done()
			var event *agentproto.AgentEvent
			var handleErr error
			if progressHandler, ok := connector.Handler.(ProgressCommandHandler); ok {
				event, handleErr = progressHandler.HandleWithProgress(runContext, command, func(progress *agentproto.AgentEvent) {
					select {
					case outgoing <- progress:
					case <-runContext.Done():
					}
				})
			} else {
				event, handleErr = connector.Handler.Handle(runContext, command)
			}
			if handleErr != nil {
				event = &agentproto.AgentEvent{Event: &agentproto.AgentEvent_CommandResult{
					CommandResult: &agentproto.CommandResult{
						CommandId:    commandId(command),
						Success:      false,
						ErrorCode:    "command_failed",
						ErrorMessage: handleErr.Error(),
						Terminal:     true,
						CompletedAt:  time.Now().Unix(),
					},
				}}
			}
			if event != nil {
				select {
				case outgoing <- event:
				case <-runContext.Done():
				}
			}
		}(command)
	}
}

func (connector *Connector) sendHeartbeats(ctx context.Context, outgoing chan<- *agentproto.AgentEvent) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	var sequence atomic.Uint64
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			if connector.Status != nil {
				connector.Status.heartbeat()
			}
			sequenceValue := sequence.Add(1)
			event := &agentproto.AgentEvent{Event: &agentproto.AgentEvent_Heartbeat{Heartbeat: &agentproto.Heartbeat{
				UnixTime:        now.Unix(),
				ProtocolVersion: "agent.v1",
				Sequence:        sequenceValue,
			}}}
			select {
			case outgoing <- event:
			case <-ctx.Done():
				return
			}
			if !hardwareSnapshotDue(sequenceValue) {
				continue
			}
			snapshot, err := connector.Handler.Handle(ctx, &agentproto.AgentCommand{
				Command: &agentproto.AgentCommand_GetHardwareSnapshot{GetHardwareSnapshot: &agentproto.GetHardwareSnapshotCommand{
					CommandId: fmt.Sprintf("status-%d", sequenceValue),
				}},
			})
			if err == nil && snapshot != nil {
				select {
				case outgoing <- snapshot:
				case <-ctx.Done():
					return
				}
			}
		}
	}
}

func hardwareSnapshotDue(sequence uint64) bool {
	return sequence%3 == 0
}

func (connector *Connector) logWarn(message string, err error) {
	if connector.Logger != nil {
		connector.Logger.Warn(message, "error", err)
	}
}

func commandId(command *agentproto.AgentCommand) string {
	switch value := command.GetCommand().(type) {
	case *agentproto.AgentCommand_GetHardwareSnapshot:
		return value.GetHardwareSnapshot.GetCommandId()
	case *agentproto.AgentCommand_ExecuteHardware:
		return value.ExecuteHardware.GetCommandId()
	case *agentproto.AgentCommand_CaptureCardProfile:
		return value.CaptureCardProfile.GetCommandId()
	case *agentproto.AgentCommand_AcquireSimSession:
		return value.AcquireSimSession.GetCommandId()
	case *agentproto.AgentCommand_Authenticate:
		return value.Authenticate.GetCommandId()
	case *agentproto.AgentCommand_ReadSmsc:
		return value.ReadSmsc.GetCommandId()
	case *agentproto.AgentCommand_Cancel:
		return value.Cancel.GetCommandId()
	case *agentproto.AgentCommand_Pin:
		return value.Pin.GetCommandId()
	default:
		return ""
	}
}
