package server

import (
	"errors"
	"net/http"
	"strings"

	"github.com/springai/VoNet-Core/core/public/device"
	"github.com/springai/VoNet-Core/core/public/modem"
	"github.com/springai/VoNet-Core/core/public/pcsc"
	"github.com/springai/VoNet-Core/core/public/pcscimei"
	"github.com/springai/VoNet-Core/core/vonet/store"
)

func (s *Server) routePCSCIMEIPoolAPI(w http.ResponseWriter, r *http.Request, cleanPath string) bool {
	if cleanPath == "pcsc-imei-pool" {
		s.handlePCSCIMEIPool(w, r)
		return true
	}
	if strings.HasPrefix(cleanPath, "pcsc-imei-pool/") {
		s.handlePCSCIMEIPoolItem(w, r, strings.TrimPrefix(cleanPath, "pcsc-imei-pool/"))
		return true
	}
	return false
}

func (s *Server) handlePCSCIMEIPool(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		s.writePCSCIMEIPool(w, r)
		return
	}
	w.Header().Set("Allow", http.MethodGet)
	writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "IMEI pool is read-only")
}

func (s *Server) handlePCSCIMEIPoolItem(w http.ResponseWriter, r *http.Request, imei string) {
	w.Header().Set("Allow", http.MethodGet)
	writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "IMEI pool is read-only")
}

func (s *Server) writePCSCIMEIPool(w http.ResponseWriter, r *http.Request) {
	values, err := s.store.ListPCSCIMEIPool(r.Context())
	if err != nil {
		s.writeStoreError(w, err)
		return
	}
	items := make([]map[string]any, 0, len(values))
	for _, value := range values {
		status := "available"
		if value.CardICCID != "" {
			status = "bound"
		}
		items = append(items, map[string]any{
			"imei":             value.IMEI,
			"status":           status,
			"bound_card_iccid": value.CardICCID,
			"bound_card_name":  value.CardName,
			"created_at":       value.CreatedAt.Unix(),
			"updated_at":       value.UpdatedAt.Unix(),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{"items": items}})
}

func (s *Server) writePCSCIMEIError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrPCSCIMEIExists):
		writeError(w, http.StatusConflict, "pcsc_imei_exists", "this IMEI already exists in the pool")
	case errors.Is(err, store.ErrPCSCIMEIInUse):
		writeError(w, http.StatusConflict, "pcsc_imei_in_use", "this IMEI is bound to a SIM card; rebind the card before editing or deleting it")
	case errors.Is(err, store.ErrPCSCIMEIUnavailable):
		writeError(w, http.StatusConflict, "pcsc_imei_unavailable", "this IMEI is unavailable")
	case errors.Is(err, store.ErrPCSCIMEIPoolExhausted):
		writeError(w, http.StatusConflict, "pcsc_imei_pool_exhausted", "the PCSC IMEI pool has no available values")
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "pcsc_imei_not_found", "the device IMEI lease or requested pool IMEI was not found")
	case errors.Is(err, store.ErrImmutableReaderDeviceType):
		writeError(w, http.StatusConflict, "immutable_reader_device_type", "USB SIM reader device type cannot be changed to or from another device type")
	case errors.Is(err, pcscimei.ErrInvalidIMEI):
		writeError(w, http.StatusBadRequest, "invalid_imei", pcscimei.ErrInvalidIMEI.Error())
	default:
		s.writeStoreError(w, err)
	}
}

func isReaderDeviceType(value string) bool {
	return store.NormalizeDeviceType(value) == store.DeviceTypeUSBSIMReader
}

func validateReaderTypeTransition(current, next string) error {
	if isReaderDeviceType(current) != isReaderDeviceType(next) {
		return store.ErrImmutableReaderDeviceType
	}
	return nil
}

func validatePCSCPhysicalType(requested string, entry device.Device) error {
	if (entry.Candidate.HardwareKind == pcsc.HardwareKind) != isReaderDeviceType(requested) {
		return store.ErrImmutableReaderDeviceType
	}
	return nil
}

func pcscSerial(entry device.Device) string {
	return strings.TrimSpace(entry.Candidate.SerialNumber)
}

func pcscEntryMatches(entry device.Device, id, serial, usbPath string) bool {
	if entry.Candidate.HardwareKind != pcsc.HardwareKind {
		return false
	}
	entrySerial := pcscSerial(entry)
	if serial != "" && entrySerial != "" {
		return serial == entrySerial
	}
	if id != "" && entry.ID == id && (serial == "" || entrySerial == serial) {
		return true
	}
	return usbPath != "" && strings.TrimSpace(entry.Candidate.USBPath) == usbPath
}

func findPCSCDiscoveredDevice(devices []device.Device, id, serial, usbPath string) *device.Device {
	var matches []*device.Device
	for index := range devices {
		if pcscEntryMatches(devices[index], id, serial, usbPath) {
			matches = append(matches, &devices[index])
		}
	}
	if len(matches) != 1 {
		return nil
	}
	return matches[0]
}

func pcscPhysicalMatchScore(configuredID string, config store.Device, entry device.Device) int {
	if !pcscEntryMatches(entry, configuredID, strings.TrimSpace(config.ControlDevice), strings.TrimSpace(config.USBPath)) {
		return 0
	}
	score := 300
	if pcscSerial(entry) != "" && strings.TrimSpace(config.ControlDevice) == pcscSerial(entry) {
		score += 200
	}
	if entry.ID == configuredID {
		score += 25
	}
	return score
}

func isDJIEntry(entry device.Device) bool {
	return modem.IsDJI4GUSB(entry.Candidate.VendorID, entry.Candidate.ProductID) ||
		modem.IsBaiwangDevice(entry.Candidate.Product)
}
