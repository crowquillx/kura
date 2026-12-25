# internal/artwork

Downloads images once into `<data dir>/images` and serves them from there. The published tree gets **copies** of these files as regular files (through the publisher, tracked in its manifest), because Silo's NFO provider skips a symlinked image.

```go
c := artwork.New(artwork.Config{Dir: filepath.Join(dataDir, "images")})
ext, size, err := c.Fetch(ctx, "https://s4.anilist.co/…/bx20.jpg")
data, ok := c.Load(url, ext)
```

## Rules

A download is refused (`ErrRefused`) unless the URL uses `https`, carries no credentials and names a host on the allow-list. The default list is the hosts the metadata services' own replies point at: `s4.anilist.co` (AniList's covers and banners), `artworks.thetvdb.com` and `image.tmdb.org` (the stills and show images in ani.zip's replies; only the first was seen in practice).

The reply must declare an `image/…` content type, be at most 10 MiB, and start with the bytes of a JPEG, PNG, WebP or GIF (`ErrNotImage` otherwise): the extension of the cached file comes from the bytes, not from the URL or the header. Redirects are not followed. At most two requests a second; one retry.

The cache file is named after the SHA-256 of the URL. It is written to a temporary name and renamed.

## State

The application keeps one row per URL in `metadata_images` (`pending`, `ok`, `failed` after three attempts, `refused`), so a refused or broken image is not asked for again and a failure never blocks a publish. The row also holds the file's size and, once a plan has needed the image, its SHA-256: a plan looks at the file's size (`Size`) and reads the file (`Load`) only to publish it. A file that is missing or no longer the one downloaded is not published, and a copy published before stays. Nothing downloads it again on its own.

These files are images Kura fetched from metadata services. They are never media: this package reads nothing under a library or mount root, and its one file read carries the `//kura:allow-content-io` exception with that reason.
