package server

import (
	"net/http"

	netcheck "github.com/springai/VoNet-Core/core/vonet/connectivity"
)

func (s *Server) handleNetworkConnectivitySettings(w http.ResponseWriter, r *http.Request) {
	if s.connectivity == nil {
		writeError(w, http.StatusServiceUnavailable, "network_connectivity_unavailable", "network connectivity monitor is unavailable")
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{"data": s.connectivity.State()})
	case http.MethodPut:
		var request struct {
			Target                  *string `json:"target"`
			SuccessIntervalMinutes  *int    `json:"success_interval_minutes"`
			FailureIntervalSeconds  *int    `json:"failure_interval_seconds"`
			RecoveryIntervalSeconds *int    `json:"recovery_interval_seconds"`
			FailureThreshold        *int    `json:"failure_threshold"`
			IntervalMinutes         *int    `json:"interval_minutes"`
		}
		if err := s.decodeJSON(w, r, &request); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		current := s.connectivity.State()
		config := netcheck.Config{
			Target:                  current.Target,
			SuccessIntervalMinutes:  current.SuccessIntervalMinutes,
			FailureIntervalSeconds:  current.FailureIntervalSeconds,
			RecoveryIntervalSeconds: current.RecoveryIntervalSeconds,
			FailureThreshold:        current.FailureThreshold,
		}
		if request.Target != nil {
			config.Target = *request.Target
		}
		if request.SuccessIntervalMinutes != nil {
			config.SuccessIntervalMinutes = *request.SuccessIntervalMinutes
		}
		if request.FailureIntervalSeconds != nil {
			config.FailureIntervalSeconds = *request.FailureIntervalSeconds
		}
		if request.RecoveryIntervalSeconds != nil {
			config.RecoveryIntervalSeconds = *request.RecoveryIntervalSeconds
		}
		if request.IntervalMinutes != nil {
			config.SuccessIntervalMinutes = *request.IntervalMinutes
		}
		if request.FailureThreshold != nil {
			config.FailureThreshold = *request.FailureThreshold
		}
		state, err := s.connectivity.Update(r.Context(), config)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_network_connectivity", err.Error())
			return
		}
		s.recordAudit(r.Context(), "admin", "settings.network_connectivity", "settings", "network_connectivity", "success", "TCP connectivity settings updated")
		writeJSON(w, http.StatusOK, map[string]any{"data": state})
	default:
		w.Header().Set("Allow", "GET, PUT")
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
	}
}
