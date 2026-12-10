package httpapi

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/Swastik221/Exit/backend/internal/domain"
	"github.com/Swastik221/Exit/backend/internal/store"
)

type RegisterDeviceRequest struct {
	Wallet    string          `json:"wallet"`
	PushToken string          `json:"pushToken"`
	Platform  domain.Platform `json:"platform"`
}

func (s *Server) registerDevice(w http.ResponseWriter, r *http.Request) error {
	var req RegisterDeviceRequest
	if err := decodeJSON(r, &req); err != nil {
		return err
	}
	wallet, err := s.identity(r, req.Wallet)
	if err != nil {
		return err
	}
	req.Wallet = wallet
	if req.PushToken == "" || len(req.PushToken) > 4096 {
		return badRequest("pushToken is required")
	}
	if req.Platform != domain.PlatformAndroid && req.Platform != domain.PlatformIOS {
		return badRequest(`platform must be "android" or "ios"`)
	}
	d, err := s.store.UpsertDevice(r.Context(), req.Wallet, req.PushToken, req.Platform)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, d)
	return nil
}

type UnregisterDeviceRequest struct {
	Wallet    string `json:"wallet,omitempty"`
	PushToken string `json:"pushToken"`
}

// unregisterDevice removes a push token owned by the wallet (sign-out / disconnect).
func (s *Server) unregisterDevice(w http.ResponseWriter, r *http.Request) error {
	var req UnregisterDeviceRequest
	if err := decodeJSON(r, &req); err != nil {
		return err
	}
	wallet, err := s.identity(r, req.Wallet)
	if err != nil {
		return err
	}
	if req.PushToken == "" {
		return badRequest("pushToken is required")
	}
	if err := s.store.DeleteDevice(r.Context(), wallet, req.PushToken); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

type CreateWatchRequest struct {
	Wallet string `json:"wallet"`
	Mint   string `json:"mint"`
}

// createWatch is idempotent: 201 when created, 200 when it already existed.
func (s *Server) createWatch(w http.ResponseWriter, r *http.Request) error {
	var req CreateWatchRequest
	if err := decodeJSON(r, &req); err != nil {
		return err
	}
	wallet, err := s.identity(r, req.Wallet)
	if err != nil {
		return err
	}
	req.Wallet = wallet
	if err := domain.ValidateAddress(req.Mint); err != nil {
		return badRequest("mint: " + err.Error())
	}
	watch, created, err := s.store.AddWatch(r.Context(), req.Wallet, req.Mint)
	if err != nil {
		return err
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, watch)
	return nil
}

// deleteWatch requires ?wallet= to match the watch owner.
// TODO(auth): replace with a SIWS session once wallet auth lands.
func (s *Server) deleteWatch(w http.ResponseWriter, r *http.Request) error {
	id, err := strconv.ParseInt(r.PathValue("watchId"), 10, 64)
	if err != nil || id <= 0 {
		return badRequest("watchId must be a positive integer")
	}
	wallet, err := s.identity(r, r.URL.Query().Get("wallet"))
	if err != nil {
		return err
	}
	if err := s.store.RemoveWatch(r.Context(), id, wallet); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return notFound("watch not found for this wallet")
		}
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) listWatches(w http.ResponseWriter, r *http.Request) error {
	wallet, err := s.pathIdentity(r)
	if err != nil {
		return err
	}
	items, err := s.store.Watches(r.Context(), wallet)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, ListResponse[domain.Watch]{Items: items})
	return nil
}

func (s *Server) listAlerts(w http.ResponseWriter, r *http.Request) error {
	wallet, err := s.pathIdentity(r)
	if err != nil {
		return err
	}
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if limit, err = strconv.Atoi(v); err != nil || limit < 1 || limit > 200 {
			return badRequest("limit must be between 1 and 200")
		}
	}
	items, err := s.store.AlertsForWallet(r.Context(), wallet, limit)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, ListResponse[domain.Alert]{Items: items})
	return nil
}

// ---- deprecated Phase 1 watchlist routes -------------------------------------

type AddWatchlistRequest struct {
	Mint string `json:"mint"`
}

func (s *Server) legacyListWatchlist(w http.ResponseWriter, r *http.Request) error {
	return s.listWatches(w, r)
}

func (s *Server) legacyAddWatchlist(w http.ResponseWriter, r *http.Request) error {
	wallet, err := s.pathIdentity(r)
	if err != nil {
		return err
	}
	var req AddWatchlistRequest
	if err := decodeJSON(r, &req); err != nil {
		return err
	}
	if err := domain.ValidateAddress(req.Mint); err != nil {
		return badRequest("mint: " + err.Error())
	}
	item, err := s.store.AddToWatchlist(r.Context(), wallet, req.Mint)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, item)
	return nil
}

func (s *Server) legacyRemoveWatchlist(w http.ResponseWriter, r *http.Request) error {
	wallet, err := s.pathIdentity(r)
	if err != nil {
		return err
	}
	mint := r.PathValue("mint")
	if err := domain.ValidateAddress(mint); err != nil {
		return badRequest("mint: " + err.Error())
	}
	if err := s.store.RemoveFromWatchlist(r.Context(), wallet, mint); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return notFound("token is not on this wallet's watchlist")
		}
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
