package app

import (
	"encoding/json"
	"slices"
)

// Keep the old target's merge baseline and credential references on upgrade.
const legacySyncID = "legacy"

func (s *Settings) UnmarshalJSON(data []byte) error {
	type plain Settings
	var wire struct {
		plain
		Sync syncPrefs
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	*s = Settings(wire.plain)
	if slices.Contains(s.BackupScope.Omit, "ai") {
		s.BackupScope.AI = false
	}
	if p := wire.Sync; p.Kind != "" && len(s.SyncServices) == 0 {
		p.ID = legacySyncID
		if p.PassRef == "" {
			p.PassRef = p.AutoRef
		}
		s.SyncServices, s.ActiveSyncID = []syncPrefs{p}, p.ID
	}
	return nil
}

func (s Settings) syncService(id string) syncPrefs {
	for _, p := range s.SyncServices {
		if p.ID == id {
			return p.withProxy(s.ProxyURL)
		}
	}
	return syncPrefs{}
}

func (s Settings) activeSync() syncPrefs { return s.syncService(s.ActiveSyncID) }

func (s *Settings) putSyncService(p syncPrefs) {
	p.proxyURL = ""
	s.SyncServices = slices.Clone(s.SyncServices)
	for i, old := range s.SyncServices {
		if old.ID == p.ID {
			s.SyncServices[i] = p
			return
		}
	}
	if len(s.SyncServices) == 0 {
		s.ActiveSyncID = p.ID
	}
	s.SyncServices = append(s.SyncServices, p)
}

func (a *workspace) enableSyncService(p syncPrefs) {
	if a.backupBusy || p.ID == "" || a.cfg.syncService(p.ID) != p.withProxy(a.cfg.ProxyURL) {
		return
	}
	cfg := a.cfg
	cfg.ActiveSyncID = p.ID
	if a.savePreferences(cfg) {
		a.refreshBackupPage()
	}
}

func (a *workspace) deleteSyncService(p syncPrefs) error {
	cfg := a.cfg
	cfg.SyncServices = slices.DeleteFunc(slices.Clone(cfg.SyncServices), func(row syncPrefs) bool { return row.ID == p.ID })
	if p.ID == cfg.ActiveSyncID {
		cfg.ActiveSyncID = ""
	}
	if err := saveSettings(cfg); err != nil {
		return err
	}
	a.applyPreferences(cfg)
	delete(a.syncTests, p.ID)
	cfg.cleanSyncSecrets(p)
	return nil
}

func (s Settings) cleanSyncSecrets(old syncPrefs) {
	for _, ref := range []string{old.KeyRef, old.PassRef} {
		if ref != "" && !slices.ContainsFunc(s.SyncServices, func(p syncPrefs) bool { return p.KeyRef == ref || p.PassRef == ref || p.AutoRef == ref }) {
			_ = credentials.Delete(ref)
		}
	}
}
