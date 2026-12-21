package main

// selectActiveGameProfile chooses settings for the foreground game process.
// When foreground detection is unavailable or that process has no profile,
// sorted detected names provide a deterministic fallback.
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
