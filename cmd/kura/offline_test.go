package main

import "github.com/crowquillx/kura/internal/app"

// No test of this package reaches AniList, ani.zip or an image host: the
// metadata services are "none" for the whole test binary.
func init() { metadataServices = func() app.MetadataServices { return app.MetadataServices{} } }
