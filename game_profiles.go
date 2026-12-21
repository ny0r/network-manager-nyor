package main

import "sort"

// selectActiveGameProfile prefers the settings for the process that owns the
// foreground game window. If foreground detection is unavailable, or that game
// has no profile, it falls back to the first matching sorted executable name.
func selectActiveGameProfile(
	gameNames []string,
	pidNames map[uint32]string,
	foregroundPID uint32,
	profiles map[string]GameProfile,
) (string, GameProfile, bool) {
	if foregroundPID != 0 {
		if name := pidNames[foregroundPID]; name != "" {
			if profile, ok := profiles[name]; ok {
				return name, profile, true
			}
		}
	}
	for _, name := range gameNames {
		if profile, ok := profiles[name]; ok {
			return name, profile, true
		}
	}
	return "", GameProfile{}, false
}

// gameProfileProcessIDs scopes a per-game priority override to processes with
// the selected executable name. The sorted return order is deterministic.
func gameProfileProcessIDs(gamePIDs []uint32, pidNames map[uint32]string, profileName string) []uint32 {
	if profileName == "" {
		return nil
	}
	out := make([]uint32, 0, len(gamePIDs))
	for _, pid := range gamePIDs {
		if pid != 0 && pidNames[pid] == profileName {
			out = append(out, pid)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}
