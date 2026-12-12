package migrate

// Bundle is the decrypted, uncompressed payload structure that lives inside
// the .eclipse envelope. It's a path→content map rather than typed struct
// fields so we don't have to maintain typed bindings as new storage layers
// are added — export just walks dataDir, import writes the tree back.
type Bundle struct {
	// Meta fields shown to the user before committing an import.
	ExportedAt      int64             `json:"exportedAt"`      // unix millis
	EclipseVersion  string            `json:"eclipseVersion"`  // e.g. "1.0.41"
	Counts          map[string]int    `json:"counts"`          // accounts, tasks, etc. — for preview dialog
	// Files is the tree payload. Keys are relative paths under dataDir:
	//   "data/accounts/<uuid>.json"
	//   "data/tasks/<uuid>.json"
	//   "data/proxy_groups/<uuid>.json"
	//   "config/bot_settings.json"   (license fields scrubbed)
	//   etc.
	// Values are the raw JSON bytes (base64 not needed — the whole bundle is
	// itself gzipped+encrypted, so inner JSON stays readable as strings).
	Files map[string]string `json:"files"`
}

// includedDirs lists the dataDir-relative directories that the exporter walks.
// Anything outside these is skipped. Adding a new storage layer? Add its
// relative directory here.
var includedDirs = []string{
	"data/accounts",
	"data/profiles",
	"data/tasks",
	"data/proxy_groups",
	"data/account_groups",
	"data/task_groups",
	"data/profile_groups",
	"data/harvester_configs",
	"account_groups",  // legacy location — some installs wrote here before the data/ move
	"task_groups",
	"profile_groups",
}

// includedFiles lists specific top-level files (not directories) to include.
var includedFiles = []string{
	"data/cookie_pool.json",
	"config/webhook.json",
	"config/imap_accounts.json",
	"config/bot_settings.json", // scrubbed of license_key before export
}

// scrubbedBotSettingsFields are fields in bot_settings.json that must NOT
// travel with the archive — they're bound to the destination machine.
var scrubbedBotSettingsFields = []string{
	"license_key",
	"last_license_status_code",
}

// countCategories maps bundle path prefixes to the name shown in the preview
// counts. Used to summarize "this archive contains 25 accounts, 47 tasks..."
var countCategories = map[string]string{
	"data/accounts/":           "accounts",
	"data/profiles/":           "profiles",
	"data/tasks/":              "tasks",
	"data/proxy_groups/":       "proxyGroups",
	"data/account_groups/":     "accountGroups",
	"data/task_groups/":        "taskGroups",
	"data/profile_groups/":     "profileGroups",
	"data/harvester_configs/":  "harvesterConfigs",
}
