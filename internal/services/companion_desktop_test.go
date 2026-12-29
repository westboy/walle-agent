package services

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func newDesktopTestCompanionService(t *testing.T, observer func() (bool, error)) (*CompanionService, *fakeCompanionSettingsStore, <-chan CompanionDesktopObservationDTO) {
	t.Helper()
	previousInterval := companionDesktopPollInterval
	companionDesktopPollInterval = 5 * time.Millisecond
	store := &fakeCompanionSettingsStore{}
	service := NewCompanionService(store)
	changes := make(chan CompanionDesktopObservationDTO, 16)
	service.ConfigureCompanionDesktop(observer, func(state CompanionDesktopObservationDTO) {
		changes <- state
	})
	t.Cleanup(func() {
		service.RevokeDesktopObservation()
		companionDesktopPollInterval = previousInterval
	})
	return service, store, changes
}

func TestCompanionDesktopObservationDefaultsToUnauthorizedWithoutPersistence(t *testing.T) {
	store := &fakeCompanionSettingsStore{}
	service := NewCompanionService(store)
	state, err := service.GetDesktopObservation()
	if err != nil {
		t.Fatalf("GetDesktopObservation: %v", err)
	}
	if state.Supported != companionDesktopPlatformSupported || state.Authorized || state.Observing || state.OtherAppActive {
		t.Fatalf("default state = %+v", state)
	}
	if store.setCalls != 0 {
		t.Fatalf("desktop authorization wrote settings %d times", store.setCalls)
	}
}

func TestCompanionDesktopAuthorizationIsSessionScopedAndVisibleOnly(t *testing.T) {
	if !companionDesktopPlatformSupported {
		t.Skip("Windows-only foreground probe")
	}
	var calls atomic.Int64
	service, store, _ := newDesktopTestCompanionService(t, func() (bool, error) {
		calls.Add(1)
		return true, nil
	})

	state, err := service.SetDesktopObservationAuthorized(true)
	if err != nil {
		t.Fatalf("SetDesktopObservationAuthorized: %v", err)
	}
	if !state.Authorized || state.State != companionDesktopStatePaused || state.Observing || state.OtherAppActive {
		t.Fatalf("hidden authorized state = %+v", state)
	}
	if calls.Load() != 0 {
		t.Fatal("hidden companion invoked the foreground probe")
	}

	service.SetCompanionDesktopVisible(true)
	state, err = service.GetDesktopObservation()
	if err != nil {
		t.Fatalf("GetDesktopObservation: %v", err)
	}
	if state.State != companionDesktopStateObserving || !state.Observing || !state.OtherAppActive {
		t.Fatalf("visible state = %+v", state)
	}

	restarted := NewCompanionService(store)
	restartedState, err := restarted.GetDesktopObservation()
	if err != nil {
		t.Fatalf("restarted GetDesktopObservation: %v", err)
	}
	if restartedState.Authorized || restartedState.State != companionDesktopStateUnauthorized {
		t.Fatalf("authorization survived restart: %+v", restartedState)
	}
	if store.setCalls != 0 {
		t.Fatalf("session authorization wrote settings %d times", store.setCalls)
	}
}

func TestCompanionDesktopHidePausesAndRevokeStopsProbe(t *testing.T) {
	if !companionDesktopPlatformSupported {
		t.Skip("Windows-only foreground probe")
	}
	var calls atomic.Int64
	service, _, _ := newDesktopTestCompanionService(t, func() (bool, error) {
		calls.Add(1)
		return false, nil
	})
	if _, err := service.SetDesktopObservationAuthorized(true); err != nil {
		t.Fatal(err)
	}
	service.SetCompanionDesktopVisible(true)
	if _, err := service.GetDesktopObservation(); err != nil {
		t.Fatal(err)
	}

	service.SetCompanionDesktopVisible(false)
	state, err := service.GetDesktopObservation()
	if err != nil {
		t.Fatal(err)
	}
	if !state.Authorized || state.State != companionDesktopStatePaused || state.Observing || state.OtherAppActive {
		t.Fatalf("paused state = %+v", state)
	}
	hiddenCalls := calls.Load()
	time.Sleep(25 * time.Millisecond)
	if calls.Load() != hiddenCalls {
		t.Fatal("hidden companion kept polling the foreground window")
	}

	state, err = service.SetDesktopObservationAuthorized(false)
	if err != nil {
		t.Fatal(err)
	}
	if state.Authorized || state.State != companionDesktopStateUnauthorized {
		t.Fatalf("revoked state = %+v", state)
	}
	revokedCalls := calls.Load()
	time.Sleep(25 * time.Millisecond)
	if calls.Load() != revokedCalls {
		t.Fatal("revoked authorization kept polling the foreground window")
	}
}

func TestCompanionDesktopProbeFailureDegradesAndRecovers(t *testing.T) {
	if !companionDesktopPlatformSupported {
		t.Skip("Windows-only foreground probe")
	}
	var failing atomic.Bool
	failing.Store(true)
	service, _, _ := newDesktopTestCompanionService(t, func() (bool, error) {
		if failing.Load() {
			return false, errors.New("probe unavailable")
		}
		return true, nil
	})
	if _, err := service.SetDesktopObservationAuthorized(true); err != nil {
		t.Fatal(err)
	}
	service.SetCompanionDesktopVisible(true)
	state, err := service.GetDesktopObservation()
	if err != nil {
		t.Fatal(err)
	}
	if state.State != companionDesktopStateUnavailable || state.Observing || state.OtherAppActive {
		t.Fatalf("failed probe state = %+v", state)
	}

	failing.Store(false)
	state, err = service.GetDesktopObservation()
	if err != nil {
		t.Fatal(err)
	}
	if state.State != companionDesktopStateObserving || !state.Observing || !state.OtherAppActive {
		t.Fatalf("recovered probe state = %+v", state)
	}
}

func TestCompanionDesktopUnsupportedPlatformRejectsAuthorization(t *testing.T) {
	if companionDesktopPlatformSupported {
		t.Skip("unsupported-platform branch")
	}
	service, _, _ := newDesktopTestCompanionService(t, func() (bool, error) {
		t.Fatal("unsupported platform invoked observer")
		return false, nil
	})
	state, err := service.SetDesktopObservationAuthorized(true)
	if err != nil {
		t.Fatal(err)
	}
	if state.Supported || state.Authorized || state.State != companionDesktopStateUnsupported {
		t.Fatalf("unsupported state = %+v", state)
	}
}
