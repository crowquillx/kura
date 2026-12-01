package datasets

import "github.com/crowquillx/kura/internal/store/db"

func overrideSuppressNaruto(now string) db.InsertMappingOverrideParams {
	return db.InsertMappingOverrideParams{Action: "suppress", AnidbAid: 239, Provider: "tvdb", Segments: "[]", Reason: "test", CreatedAt: now}
}
