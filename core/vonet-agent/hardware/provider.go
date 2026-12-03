package hardware

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/springai/VoNet-Core/core/public/agentproto"
	"github.com/springai/VoNet-Core/core/public/device"
	"github.com/springai/VoNet-Core/core/public/pcsc"
)

type Provider struct {
	manager *device.Manager
	cards   *pcsc.Service
	agentID string

	mu       sync.Mutex
	sessions map[string]simSession
	pins     map[string]pinCredential
	running  map[string]*runningCommand
	pcsc     *pcscRefreshTracker
	logger   *slog.Logger
}

type simSession struct {
	selector           pcsc.Selector
	expectedICCID      string
	expiresAt          time.Time
	hardwareGeneration string
	cardGeneration     string
	identity           pcsc.Identity
	application        string
	pin                string
	lastChallenge      string
	usedChallenges     map[string]struct{}
}

type pinCredential struct {
	pin       string
	expiresAt time.Time
}

type runningCommand struct {
	cancel context.CancelFunc
}

func New(manager *device.Manager, cards *pcsc.Service, logger *slog.Logger) *Provider {
	return &Provider{
		manager:  manager,
		cards:    cards,
		sessions: make(map[string]simSession),
		pins:     make(map[string]pinCredential),
		running:  make(map[string]*runningCommand),
		pcsc:     newPCSCRefreshTracker(),
		logger:   logger,
	}
}

func (provider *Provider) SetAgentID(agentID string) {
	provider.mu.Lock()
	defer provider.mu.Unlock()
	provider.agentID = strings.TrimSpace(agentID)
}

func (provider *Provider) Handle(ctx context.Context, command *agentproto.AgentCommand) (*agentproto.AgentEvent, error) {
	switch value := command.GetCommand().(type) {
	case *agentproto.AgentCommand_GetHardwareSnapshot:
		return provider.hardwareSnapshot(ctx, value.GetHardwareSnapshot.GetCommandId())
	case *agentproto.AgentCommand_ExecuteHardware:
		return provider.executeTracked(ctx, value.ExecuteHardware, nil)
	case *agentproto.AgentCommand_CaptureCardProfile:
		return provider.captureCardProfile(ctx, value.CaptureCardProfile)
	case *agentproto.AgentCommand_AcquireSimSession:
		return provider.acquireSimSession(ctx, value.AcquireSimSession)
	case *agentproto.AgentCommand_Authenticate:
		return provider.authenticate(ctx, value.Authenticate)
	case *agentproto.AgentCommand_ReadSmsc:
		return provider.readSMSC(ctx, value.ReadSmsc)
	case *agentproto.AgentCommand_Cancel:
		targetCommandID := value.Cancel.GetTargetCommandId()
		if targetCommandID == "" {
			targetCommandID = value.Cancel.GetSessionId()
		}
		provider.cancelCommand(targetCommandID)
		if sessionID := value.Cancel.GetSessionId(); sessionID != "" {
			provider.cancelSession(sessionID)
		}
		return commandResult(value.Cancel.GetCommandId(), true, ""), nil
	case *agentproto.AgentCommand_Pin:
		return provider.handlePIN(ctx, value.Pin)
	default:
		return nil, errors.New("unsupported agent command")
	}
}

func (provider *Provider) HandleWithProgress(
	ctx context.Context,
	command *agentproto.AgentCommand,
	emit func(*agentproto.AgentEvent),
) (*agentproto.AgentEvent, error) {
	if execute := command.GetExecuteHardware(); execute != nil {
		return provider.executeTracked(ctx, execute, emit)
	}
	return provider.Handle(ctx, command)
}

func (provider *Provider) executeTracked(
	ctx context.Context,
	command *agentproto.ExecuteHardwareCommand,
	emit func(*agentproto.AgentEvent),
) (*agentproto.AgentEvent, error) {
	commandID := strings.TrimSpace(command.GetCommandId())
	commandContext, cancel := context.WithCancel(ctx)
	runner := &runningCommand{cancel: cancel}
	if commandID != "" {
		provider.mu.Lock()
		if previous := provider.running[commandID]; previous != nil {
			previous.cancel()
		}
		provider.running[commandID] = runner
		provider.mu.Unlock()
	}
	defer func() {
		cancel()
		if commandID != "" {
			provider.mu.Lock()
			if provider.running[commandID] == runner {
				delete(provider.running, commandID)
			}
			provider.mu.Unlock()
		}
	}()
	return provider.executeHardware(commandContext, command, emit)
}

func (provider *Provider) cancelCommand(commandID string) {
	provider.mu.Lock()
	runner := provider.running[strings.TrimSpace(commandID)]
	delete(provider.running, strings.TrimSpace(commandID))
	provider.mu.Unlock()
	if runner != nil {
		runner.cancel()
	}
}

func (provider *Provider) hardwareSnapshot(ctx context.Context, commandID string) (*agentproto.AgentEvent, error) {
	provider.cleanupExpiredCredentials()
	// Discover newly attached hardware before publishing the snapshot. This
	// call enumerates USB/PCSC readers but does not read SIM identity files.
	_, _ = provider.manager.Discover(ctx)
	readers, readersErr := provider.cards.Readers(ctx)
	// Routine status and rescan commands must not force identity APDUs for
	// already-known cards. The PCSC tracker still reads newly discovered
	// readers immediately and detects ATR/presence changes.
	forceIdentityRead := forcePCSCIdentityRead(commandID)
	for _, item := range provider.manager.List() {
		if !item.Discovered {
			continue
		}
		if item.Candidate.HardwareKind != pcsc.HardwareKind {
			_, _ = provider.manager.Refresh(ctx, item.ID)
			continue
		}
		if readersErr != nil && item.Snapshot != nil && !forceIdentityRead {
			continue
		}
		readerState, readerFound := pcscReaderStateFor(readers, item.Candidate)
		if !readerFound {
			readerState = pcscReaderState{}
		}
		refresh, reason := provider.pcsc.shouldRefresh(
			item.ID, readerState, item.Snapshot != nil, forceIdentityRead, time.Now(),
		)
		if !refresh {
			continue
		}
		_, err := provider.manager.Refresh(ctx, item.ID)
		provider.pcsc.markAttempt(item.ID, time.Now(), err == nil)
		if provider.logger != nil {
			provider.logger.Info(
				"PCSC identity refresh",
				"device_id", item.ID,
				"reason", reason,
				"success", err == nil,
			)
		}
	}
	devices := provider.manager.List()
	snapshot := &agentproto.HardwareSnapshot{CapturedAt: time.Now().Unix()}
	for _, item := range devices {
		serialized := item
		serialized.RemoteHardwareGeneration = item.Candidate.USBGeneration
		payload, _ := json.Marshal(serialized)
		snapshot.Devices = append(snapshot.Devices, &agentproto.DeviceSnapshot{
			DeviceId:     item.ID,
			Name:         item.Candidate.Product,
			HardwareKind: item.Candidate.HardwareKind,
			Discovered:   item.Discovered,
			PayloadJson:  string(payload),
		})
	}
	snapshot.CommandId = commandID
	return &agentproto.AgentEvent{Event: &agentproto.AgentEvent_HardwareSnapshot{HardwareSnapshot: snapshot}}, nil
}

func (provider *Provider) executeHardware(
	ctx context.Context,
	command *agentproto.ExecuteHardwareCommand,
	emit func(*agentproto.AgentEvent),
) (*agentproto.AgentEvent, error) {
	action := strings.ToLower(strings.TrimSpace(command.GetAction()))
	var payload hardwareActionPayload
	raw := strings.TrimSpace(command.GetPayloadJson())
	if raw != "" {
		if strings.EqualFold(raw, "null") {
			return nil, fmt.Errorf("invalid payload for hardware action %q", action)
		}
		decoder := json.NewDecoder(strings.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&payload); err != nil {
			return nil, fmt.Errorf("invalid payload for hardware action %q: %w", action, err)
		}
		if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("invalid payload for hardware action %q: multiple JSON values", action)
		}
	} else if !hardwareActionAllowsEmptyPayload(action) {
		return nil, fmt.Errorf("payload is required for hardware action %q", action)
	}
	if err := validateHardwareActionPayload(action, payload); err != nil {
		return nil, err
	}
	switch action {
	case "at":
		if strings.TrimSpace(payload.Command) == "" {
			return nil, errors.New("AT command is required")
		}
		return provider.jsonCall(command.GetCommandId(), provider.manager.ExecuteAT, ctx, command.GetDeviceId(), payload.Command)
	case "at_sensitive":
		if strings.TrimSpace(payload.Command) == "" {
			return nil, errors.New("sensitive AT command is required")
		}
		return provider.jsonCall(command.GetCommandId(), provider.manager.ExecuteSensitiveAT, ctx, command.GetDeviceId(), payload.Command)
	case "flight":
		return provider.jsonCall(command.GetCommandId(), provider.manager.SetFlight, ctx, command.GetDeviceId(), payload.Enabled)
	case "network":
		return provider.jsonCall(command.GetCommandId(), provider.manager.SetNetwork, ctx, command.GetDeviceId(), payload.Request)
	case "refresh":
		return provider.jsonCall(command.GetCommandId(), provider.manager.Refresh, ctx, command.GetDeviceId())
	case "reboot":
		return provider.jsonCall(command.GetCommandId(), provider.manager.Reboot, ctx, command.GetDeviceId())
	case "network_status":
		return provider.jsonCall(command.GetCommandId(), provider.manager.NetworkStatus, ctx, command.GetDeviceId())
	case "supports_clcc":
		return provider.jsonCall(command.GetCommandId(), provider.manager.SupportsCLCC, ctx, command.GetDeviceId())
	case "ussd":
		return provider.jsonCall(command.GetCommandId(), provider.manager.USSD, ctx, command.GetDeviceId(), payload.Code)
	case "ussd_continue":
		return provider.jsonCall(command.GetCommandId(), provider.manager.ContinueUSSD, ctx, command.GetDeviceId(), payload.Code)
	case "ussd_cancel":
		return provider.jsonCall(command.GetCommandId(), provider.manager.CancelUSSD, ctx, payload.SessionID)
	case "usb_net_mode":
		return provider.jsonCall(command.GetCommandId(), provider.manager.USBNetMode, ctx, command.GetDeviceId())
	case "usb_net_mode_set":
		return provider.jsonCall(command.GetCommandId(), provider.manager.SetUSBNetMode, ctx, command.GetDeviceId(), payload.Mode)
	case "operator_selection":
		return provider.jsonCall(command.GetCommandId(), provider.manager.OperatorSelection, ctx, command.GetDeviceId())
	case "operator_selection_set":
		return provider.jsonCall(command.GetCommandId(), provider.manager.SetOperatorSelection, ctx, command.GetDeviceId(), payload.Automatic, payload.Operator, payload.AccessTechnology)
	case "operator_reregister":
		return provider.jsonCall(command.GetCommandId(), provider.manager.ReRegisterOperator, ctx, command.GetDeviceId())
	case "operator_scan":
		return provider.jsonCall(command.GetCommandId(), provider.manager.ScanOperators, ctx, command.GetDeviceId())
	case "cells":
		return provider.jsonCall(command.GetCommandId(), provider.manager.Cells, ctx, command.GetDeviceId())
	case "cell_lock":
		return provider.jsonCall(command.GetCommandId(), provider.manager.CellLock, ctx, command.GetDeviceId())
	case "cell_lock_set":
		return provider.jsonCall(command.GetCommandId(), provider.manager.SetCellLock, ctx, command.GetDeviceId(), payload.Target)
	case "cellular_ims":
		return provider.jsonCall(command.GetCommandId(), provider.manager.CellularIMS, ctx, command.GetDeviceId())
	case "cellular_ims_set":
		return provider.jsonCall(command.GetCommandId(), provider.manager.SetCellularIMS, ctx, command.GetDeviceId(), payload.CellularIMSMode)
	case "sms_send":
		return provider.jsonCall(command.GetCommandId(), provider.manager.SendSMS, ctx, command.GetDeviceId(), payload.Recipient, payload.Text)
	case "sms_list":
		return provider.jsonCall(command.GetCommandId(), provider.manager.ListSMS, ctx, command.GetDeviceId())
	case "sms_read":
		return provider.jsonCall(command.GetCommandId(), provider.manager.ReadSMS, ctx, command.GetDeviceId(), payload.Index)
	case "sms_delete":
		return provider.jsonCall(command.GetCommandId(), provider.manager.DeleteSMS, ctx, command.GetDeviceId(), payload.Index)
	case "sms_delete_storage":
		return provider.jsonCall(command.GetCommandId(), provider.manager.DeleteSMSFromStorage, ctx, command.GetDeviceId(), payload.Storage, payload.Index)
	case "sms_delete_storage_match":
		return provider.jsonCall(command.GetCommandId(), provider.manager.DeleteSMSFromStorageIfMatches, ctx, command.GetDeviceId(), payload.Storage, payload.Index, payload.RawPDU)
	case "esim_inventory":
		return provider.jsonCall(command.GetCommandId(), provider.manager.ESIMInventory, ctx, command.GetDeviceId())
	case "esim_list":
		return provider.jsonCall(command.GetCommandId(), provider.manager.ESIMListProfiles, ctx, command.GetDeviceId())
	case "esim_switch":
		return provider.jsonCall(command.GetCommandId(), provider.manager.ESIMSwitchProfile, ctx, command.GetDeviceId(), payload.ICCID, payload.AIDHex)
	case "esim_disable":
		return provider.jsonCall(command.GetCommandId(), provider.manager.ESIMDisableProfile, ctx, command.GetDeviceId(), payload.ICCID, payload.AIDHex)
	case "esim_rename":
		return provider.jsonCall(command.GetCommandId(), provider.manager.ESIMRenameProfile, ctx, command.GetDeviceId(), payload.ICCID, payload.Nickname, payload.AIDHex)
	case "esim_download":
		result, err := provider.manager.ESIMDownloadProfile(ctx, command.GetDeviceId(), payload.Download, func(progress device.EsimProgress) {
			if emit == nil {
				return
			}
			emit(&agentproto.AgentEvent{Event: &agentproto.AgentEvent_CommandProgress{CommandProgress: &agentproto.CommandProgress{
				CommandId: command.GetCommandId(), Stage: progress.Step, Message: progress.Msg,
				UnixTime: time.Now().Unix(), Percent: int32(progress.Pct),
			}}})
		})
		if err != nil {
			return nil, err
		}
		return jsonCommandResult(command.GetCommandId(), result)
	case "esim_delete":
		return provider.jsonCall(command.GetCommandId(), provider.manager.ESIMDeleteProfile, ctx, command.GetDeviceId(), payload.ICCID, payload.AIDHex)
	case "esim_chip_info":
		return provider.jsonCall(command.GetCommandId(), provider.manager.ESIMChipInfo, ctx, command.GetDeviceId())
	case "set_sim_pin":
		return provider.jsonCall(command.GetCommandId(), provider.setSIMPin, command.GetDeviceId(), payload.Pin)
	case "set_backend":
		return provider.jsonCall(command.GetCommandId(), provider.manager.SetBackend, command.GetDeviceId(), payload.Backend)
	case "set_esim_transport":
		return provider.jsonCall(command.GetCommandId(), provider.manager.SetESIMTransport, command.GetDeviceId(), payload.ESIMTransport)
	case "release":
		provider.clearDeviceCredentials(command.GetDeviceId())
		return commandResult(command.GetCommandId(), true, ""), nil
	default:
		return nil, fmt.Errorf("unsupported hardware action %q", action)
	}
}

func (provider *Provider) captureCardProfile(ctx context.Context, command *agentproto.CaptureCardProfileCommand) (*agentproto.AgentEvent, error) {
	selector, err := provider.selectorFor(command.GetReaderId())
	if err != nil {
		return nil, err
	}
	pin := provider.pinFor(command.GetReaderId())
	snapshot, err := provider.cards.Snapshot(ctx, selector, pin)
	if err != nil {
		if snapshot.Identity.PINRequired {
			return &agentproto.AgentEvent{Event: &agentproto.AgentEvent_PinStatus{PinStatus: &agentproto.PINStatus{
				ReaderId: command.GetReaderId(), Required: true,
				Tries: int32(snapshot.Identity.PINTries), PukRequired: snapshot.Identity.PINTries == 0,
				CommandId: command.GetCommandId(),
			}}}, nil
		}
		return nil, err
	}
	identity := snapshot.Identity
	hardwareGeneration, cardGeneration := generations(snapshot.Reader, identity)
	return &agentproto.AgentEvent{Event: &agentproto.AgentEvent_CardProfile{CardProfile: &agentproto.CardProfile{
		ReaderId:           command.GetReaderId(),
		Iccid:              identity.ICCID,
		Imsi:               identity.IMSI,
		ProvisionedImsi:    identity.ProvisionedIMSI,
		MncLength:          uint32(identity.MNCLength),
		Smsc:               identity.SMSC,
		Spn:                identity.SPN,
		UsimAid:            identity.USIMAID,
		Msisdn:             identity.MSISDN,
		Gid1:               identity.GID1,
		Gid2:               identity.GID2,
		Atr:                []byte(snapshot.Reader.ATR),
		PinRequired:        identity.PINRequired,
		PinTries:           int32(identity.PINTries),
		HardwareGeneration: hardwareGeneration,
		CardGeneration:     cardGeneration,
		CommandId:          command.GetCommandId(),
	}}}, nil
}

func (provider *Provider) acquireSimSession(ctx context.Context, command *agentproto.AcquireSimSessionCommand) (*agentproto.AgentEvent, error) {
	selector, err := provider.selectorFor(command.GetReaderId())
	if err != nil {
		return nil, err
	}
	pin := provider.pinFor(command.GetReaderId())
	aid, err := provider.cards.CheckReady(ctx, selector, command.GetExpectedIccid(), pin)
	if err != nil {
		return nil, err
	}
	snapshot, err := provider.cards.Snapshot(ctx, selector, pin)
	if err != nil {
		return nil, err
	}
	hardwareGeneration, cardGeneration := generations(snapshot.Reader, snapshot.Identity)
	sessionID := randomID()
	expiresAt := time.Now().Add(30 * time.Minute)
	provider.mu.Lock()
	provider.sessions[sessionID] = simSession{
		selector:           selector,
		expectedICCID:      snapshot.Identity.ICCID,
		expiresAt:          expiresAt,
		hardwareGeneration: hardwareGeneration,
		cardGeneration:     cardGeneration,
		identity:           snapshot.Identity,
		application:        aid,
		pin:                pin,
		usedChallenges:     make(map[string]struct{}),
	}
	provider.mu.Unlock()
	return &agentproto.AgentEvent{Event: &agentproto.AgentEvent_SimSession{SimSession: &agentproto.SimSession{
		SessionId:          sessionID,
		ReaderId:           command.GetReaderId(),
		Iccid:              snapshot.Identity.ICCID,
		Application:        aid,
		ExpiresAt:          expiresAt.Unix(),
		HardwareGeneration: hardwareGeneration,
		CardGeneration:     cardGeneration,
		AgentId:            provider.agentID,
		CommandId:          command.GetCommandId(),
	}}}, nil
}

func (provider *Provider) authenticate(ctx context.Context, command *agentproto.AuthenticateCommand) (*agentproto.AgentEvent, error) {
	session, err := provider.sessionFor(command.GetSessionId())
	if err != nil {
		return nil, err
	}
	challengeID := strings.TrimSpace(command.GetChallenge().GetChallengeId())
	if challengeID == "" {
		return nil, errors.New("AKA challenge ID is required")
	}
	if command.GetChallenge().GetSessionId() != "" && command.GetChallenge().GetSessionId() != command.GetSessionId() {
		return nil, errors.New("AKA challenge session mismatch")
	}
	if expected := strings.TrimSpace(command.GetExpectedIccid()); expected != "" && !strings.EqualFold(expected, session.expectedICCID) {
		return nil, pcsc.ErrCardChanged
	}
	provider.mu.Lock()
	_, replayed := session.usedChallenges[challengeID]
	if !replayed {
		session.usedChallenges[challengeID] = struct{}{}
		session.lastChallenge = challengeID
		provider.sessions[command.GetSessionId()] = session
	}
	provider.mu.Unlock()
	if replayed {
		return nil, errors.New("AKA challenge was already consumed")
	}
	challenge := pcsc.AKAChallenge{}
	copy(challenge.RAND[:], command.GetChallenge().GetRand())
	copy(challenge.AUTN[:], command.GetChallenge().GetAutn())
	result, err := provider.cards.AuthenticateWithPreference(ctx, session.selector, session.expectedICCID, session.pin, challenge, "")
	if err != nil {
		return nil, err
	}
	return &agentproto.AgentEvent{Event: &agentproto.AgentEvent_AkaResult{AkaResult: &agentproto.AkaResult{
		Res:                    result.RES,
		Ck:                     result.CK,
		Ik:                     result.IK,
		Auts:                   result.AUTS,
		SynchronizationFailure: result.SynchronizationFailure,
		CommandId:              command.GetCommandId(),
		SessionId:              command.GetSessionId(),
		ChallengeId:            challengeID,
	}}}, nil
}

func (provider *Provider) readSMSC(ctx context.Context, command *agentproto.ReadSmscCommand) (*agentproto.AgentEvent, error) {
	session, err := provider.sessionFor(command.GetSessionId())
	if err != nil {
		return nil, err
	}
	if session.identity.SMSC == "" {
		return nil, errors.New("SIM session has no SMS service-centre address")
	}
	return commandResult(command.GetCommandId(), true, session.identity.SMSC), nil
}

func (provider *Provider) handlePIN(ctx context.Context, command *agentproto.PINCommand) (*agentproto.AgentEvent, error) {
	selector, err := provider.selectorFor(command.GetReaderId())
	if err != nil {
		return nil, err
	}
	var state pcsc.PINState
	switch strings.ToLower(strings.TrimSpace(command.GetOperation())) {
	case "status":
		state, err = provider.cards.PINStatus(ctx, selector)
	case "verify":
		state, err = provider.cards.VerifyPIN(ctx, selector, command.GetPin())
		if err == nil {
			provider.rememberPIN(command.GetReaderId(), command.GetPin())
		}
	case "change":
		state, err = provider.cards.ChangePIN(ctx, selector, command.GetPin(), command.GetNewPin())
		if err == nil {
			provider.rememberPIN(command.GetReaderId(), command.GetNewPin())
		}
	case "unblock":
		state, err = provider.cards.UnblockPIN(ctx, selector, command.GetPuk(), command.GetNewPin())
		if err == nil {
			provider.rememberPIN(command.GetReaderId(), command.GetNewPin())
		}
	default:
		return nil, fmt.Errorf("unsupported PIN operation %q", command.GetOperation())
	}
	if err != nil {
		return nil, err
	}
	return &agentproto.AgentEvent{Event: &agentproto.AgentEvent_PinStatus{PinStatus: &agentproto.PINStatus{
		ReaderId:    command.GetReaderId(),
		Required:    state.Required,
		Tries:       int32(state.Tries),
		PukRequired: state.PUKRequired,
		CommandId:   command.GetCommandId(),
	}}}, nil
}

func (provider *Provider) setSIMPin(deviceID, pin string) error {
	if err := provider.manager.SetSIMPin(deviceID, pin); err != nil {
		return err
	}
	provider.rememberPIN(deviceID, pin)
	return nil
}

func (provider *Provider) rememberPIN(identifier, pin string) {
	identifier = strings.TrimSpace(identifier)
	if identifier == "" {
		return
	}
	provider.mu.Lock()
	defer provider.mu.Unlock()
	if strings.TrimSpace(pin) == "" {
		delete(provider.pins, identifier)
		return
	}
	provider.pins[identifier] = pinCredential{pin: pin, expiresAt: time.Now().Add(30 * time.Minute)}
}

func (provider *Provider) pinFor(identifier string) string {
	identifier = strings.TrimSpace(identifier)
	provider.mu.Lock()
	defer provider.mu.Unlock()
	value, ok := provider.pins[identifier]
	if !ok {
		return ""
	}
	if time.Now().After(value.expiresAt) {
		delete(provider.pins, identifier)
		return ""
	}
	return value.pin
}

func (provider *Provider) sessionFor(sessionID string) (simSession, error) {
	sessionID = strings.TrimSpace(sessionID)
	provider.mu.Lock()
	defer provider.mu.Unlock()
	session, ok := provider.sessions[sessionID]
	if !ok {
		return simSession{}, errors.New("SIM session not found")
	}
	if time.Now().After(session.expiresAt) {
		delete(provider.sessions, sessionID)
		return simSession{}, errors.New("SIM session expired")
	}
	if session.usedChallenges == nil {
		session.usedChallenges = make(map[string]struct{})
	}
	return session, nil
}

func (provider *Provider) clearDeviceCredentials(deviceID string) {
	provider.mu.Lock()
	defer provider.mu.Unlock()
	delete(provider.pins, strings.TrimSpace(deviceID))
}

func (provider *Provider) cleanupExpiredCredentials() {
	now := time.Now()
	provider.mu.Lock()
	defer provider.mu.Unlock()
	for id, value := range provider.pins {
		if now.After(value.expiresAt) {
			delete(provider.pins, id)
		}
	}
	for id, value := range provider.sessions {
		if now.After(value.expiresAt) {
			delete(provider.sessions, id)
		}
	}
}

func (provider *Provider) ClearAllCredentials() {
	provider.mu.Lock()
	defer provider.mu.Unlock()
	clear(provider.pins)
	clear(provider.sessions)
}

func generations(reader pcsc.Reader, identity pcsc.Identity) (string, string) {
	hardware := sha256.Sum256([]byte(strings.Join([]string{reader.Name, reader.ReaderName, reader.USBSerial, reader.USBPath}, "\x00")))
	card := sha256.Sum256([]byte(strings.Join([]string{reader.ATR, identity.ICCID, hex.EncodeToString(identity.USIMAID)}, "\x00")))
	return "sha256:" + hex.EncodeToString(hardware[:8]), "sha256:" + hex.EncodeToString(card[:8])
}

func (provider *Provider) cancelSession(sessionID string) {
	provider.mu.Lock()
	delete(provider.sessions, sessionID)
	provider.mu.Unlock()
}

func (provider *Provider) selectorFor(readerID string) (pcsc.Selector, error) {
	readerID = strings.TrimSpace(readerID)
	for _, item := range provider.manager.List() {
		if item.ID != readerID && item.Candidate.ID != readerID {
			continue
		}
		return pcsc.Selector{
			ReaderName: item.Candidate.ReaderName,
			USBSerial:  item.Candidate.SerialNumber,
			USBPath:    item.Candidate.USBPath,
		}, nil
	}
	return pcsc.Selector{}, fmt.Errorf("PC/SC reader %q is not connected", readerID)
}

func generationFor(readerID string) string {
	return "reader:" + strings.TrimSpace(readerID)
}

type hardwareActionPayload struct {
	Command          string                    `json:"command"`
	Code             string                    `json:"code"`
	SessionID        string                    `json:"session_id"`
	Enabled          bool                      `json:"enabled"`
	Request          device.NetworkRequest     `json:"request"`
	Mode             int                       `json:"mode"`
	Automatic        bool                      `json:"automatic"`
	Operator         string                    `json:"operator"`
	AccessTechnology *int                      `json:"access_technology"`
	Target           *device.CellLockTarget    `json:"target"`
	CellularIMSMode  device.CellularIMSMode    `json:"cellular_ims_mode"`
	Recipient        string                    `json:"recipient"`
	Text             string                    `json:"text"`
	Index            int                       `json:"index"`
	Storage          string                    `json:"storage"`
	RawPDU           string                    `json:"raw_pdu"`
	ICCID            string                    `json:"iccid"`
	AIDHex           string                    `json:"aid_hex"`
	Nickname         string                    `json:"nickname"`
	Download         device.EsimDownloadParams `json:"download"`
	Pin              string                    `json:"pin"`
	Backend          string                    `json:"backend"`
	ESIMTransport    string                    `json:"esim_transport"`
}

func hardwareActionAllowsEmptyPayload(action string) bool {
	switch action {
	case "refresh", "reboot", "release", "network_status", "supports_clcc",
		"usb_net_mode", "operator_selection", "operator_reregister", "operator_scan",
		"cells", "cell_lock", "cellular_ims", "sms_list", "set_sim_pin",
		"esim_inventory", "esim_list", "esim_chip_info":
		return true
	default:
		return false
	}
}

func validateHardwareActionPayload(action string, payload hardwareActionPayload) error {
	requireText := func(value, name string) error {
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("%s is required for hardware action %q", name, action)
		}
		return nil
	}
	switch action {
	case "at", "at_sensitive":
		return requireText(payload.Command, "command")
	case "ussd", "ussd_continue":
		return requireText(payload.Code, "code")
	case "sms_send":
		if err := requireText(payload.Recipient, "recipient"); err != nil {
			return err
		}
		return requireText(payload.Text, "text")
	case "esim_switch", "esim_disable", "esim_delete":
		if err := requireText(payload.ICCID, "iccid"); err != nil {
			return err
		}
		return requireText(payload.AIDHex, "aid_hex")
	case "esim_rename":
		if err := requireText(payload.ICCID, "iccid"); err != nil {
			return err
		}
		return requireText(payload.Nickname, "nickname")
	case "esim_download":
		if err := requireText(payload.Download.SMDP, "smdp"); err != nil {
			return err
		}
		return requireText(payload.Download.MatchingID, "matching_id")
	case "operator_selection_set":
		if payload.Automatic {
			return nil
		}
		return requireText(payload.Operator, "operator")
	case "set_backend":
		return requireText(payload.Backend, "backend")
	case "set_esim_transport":
		return requireText(payload.ESIMTransport, "esim_transport")
	default:
		return nil
	}
}

func (provider *Provider) jsonCall(commandID string, method any, args ...any) (*agentproto.AgentEvent, error) {
	function := reflect.ValueOf(method)
	if function.Kind() != reflect.Func {
		return nil, errors.New("hardware action handler is not callable")
	}
	inputs := make([]reflect.Value, 0, len(args))
	for _, arg := range args {
		inputs = append(inputs, reflect.ValueOf(arg))
	}
	outputs := function.Call(inputs)
	values := make([]any, 0, len(outputs))
	for _, output := range outputs {
		errorType := reflect.TypeOf((*error)(nil)).Elem()
		if output.Type().Implements(errorType) {
			if !output.IsNil() {
				return nil, output.Interface().(error)
			}
			continue
		}
		values = append(values, output.Interface())
	}
	var payload any
	switch len(values) {
	case 0:
		payload = struct{}{}
	case 1:
		payload = values[0]
	default:
		payload = values
	}
	return jsonCommandResult(commandID, payload)
}

func jsonCommandResult(commandID string, payload any) (*agentproto.AgentEvent, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return commandResult(commandID, true, string(raw)), nil
}

func commandResult(commandID string, success bool, payload string) *agentproto.AgentEvent {
	return &agentproto.AgentEvent{Event: &agentproto.AgentEvent_CommandResult{CommandResult: &agentproto.CommandResult{
		CommandId:   commandID,
		Success:     success,
		PayloadJson: payload,
		Terminal:    true,
		CompletedAt: time.Now().Unix(),
	}}}
}

func randomID() string {
	value := make([]byte, 16)
	_, _ = rand.Read(value)
	return hex.EncodeToString(value)
}
