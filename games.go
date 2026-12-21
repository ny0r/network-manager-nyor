package main

// Built-in list of popular game executables (lowercase). Users can add more
// from the Games tab.
var builtinGames = map[string]bool{}

func init() {
	for _, g := range []string{
		// Shooters / competitive
		"valorant.exe", "valorant-win64-shipping.exe", "cs2.exe", "csgo.exe",
		"r5apex.exe", "overwatch.exe", "rainbowsix.exe", "rainbowsix_vulkan.exe",
		"fortniteclient-win64-shipping.exe", "tslgame.exe", "pubg.exe",
		"modernwarfare.exe", "cod.exe", "warzone.exe", "bf2042.exe", "bfv.exe",
		"escapefromtarkov.exe", "destiny2.exe", "crossfire.exe", "pointblank.exe",
		"paladins.exe", "apb.exe", "splitgate.exe", "thefinals.exe",
		// MOBA / strategy
		"dota2.exe", "leagueoflegends.exe", "league of legends.exe",
		"smite.exe", "starcraft ii.exe", "sc2_x64.exe", "aoe2de_s.exe",
		// Open world / MMO
		"gta5.exe", "gtav.exe", "fivem.exe", "rustclient.exe", "valheim.exe",
		"wow.exe", "wowclassic.exe", "ffxiv_dx11.exe", "lostark.exe",
		"pathofexile.exe", "pathofexile_x64.exe", "warframe.x64.exe",
		"ragexe.exe", "ragnarok.exe", "cabalmain.exe", "dragonnest.exe",
		"eldenring.exe", "genshinimpact.exe", "yuanshen.exe", "starrail.exe",
		"minecraft.windows.exe", "robloxplayerbeta.exe", "rocketleague.exe",
		// Mobile-game emulators (Mobile Legends, Wild Rift, etc.)
		"hd-player.exe", "dnplayer.exe", "androidemulatorex.exe", "aow_exe.exe",
		"nox.exe", "memuplay.exe",
	} {
		builtinGames[g] = true
	}
}
