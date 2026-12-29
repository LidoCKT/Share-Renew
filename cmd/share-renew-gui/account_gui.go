//go:build windows || darwin

package main

import (
	"context"
	"errors"
	"time"

	"github.com/LidoCKT/Share-Renew/internal/engine"
	"github.com/LidoCKT/Share-Renew/internal/httpclient"
	"github.com/LidoCKT/Share-Renew/internal/provider/transferit"
	"github.com/LidoCKT/Share-Renew/internal/store"
)

func (a *App) LoginMega(req LoginRequest) LoginResponse {
	proxyURL, err := httpclient.NormalizeProxyURL(req.Proxy)
	if err != nil {
		return LoginResponse{Error: err.Error()}
	}
	client, err := httpclient.NewHTTPClient(proxyURL, httpclient.DefaultTimeout*time.Second)
	if err != nil {
		return LoginResponse{Error: err.Error()}
	}
	ctx, cancel := context.WithTimeout(a.ctx, 45*time.Second)
	defer cancel()
	sid, mk, err := transferit.LoginAccount(ctx, client, req.Email, req.Password, req.MFA)
	if errors.Is(err, transferit.ErrMFARequired) {
		return LoginResponse{MFARequired: true, Error: err.Error()}
	}
	if err != nil {
		return LoginResponse{Error: err.Error()}
	}
	s := engine.ApplyMegaSession(store.LoadSettings(), req.Email, sid, mk, req.SavePassword, req.Password)
	if err := store.SaveSettings(s); err != nil {
		return LoginResponse{Error: err.Error()}
	}
	return LoginResponse{OK: true, Email: s.MegaEmail}
}

func (a *App) LogoutMega() error {
	s := engine.ClearMegaSession(store.LoadSettings())
	return store.SaveSettings(s)
}

func (a *App) SaveSettings(s store.Settings) error {
	// Keep existing MEGA session intact when saving general preferences.
	s = engine.PreserveMegaSession(s, store.LoadSettings())
	return store.SaveSettings(s)
}

func (a *App) GetHistory() []store.HistoryEntry {
	return store.LoadHistory()
}

func (a *App) ClearHistory() error {
	return store.ClearHistory()
}
