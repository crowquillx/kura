package testfakes

import (
	"bytes"
	"crypto/sha1" //nolint:gosec // a v1 info hash is the SHA-1 of the info dictionary
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
)

// TorrentFile builds a synthetic BitTorrent v1 .torrent holding the files,
// under the name, and returns it with its info hash. One file makes a
// single-file torrent named after it.
func TorrentFile(name string, files ...FakeFile) (data []byte, infoHash string) {
	info := map[string]any{"name": name, "piece length": 262144, "pieces": strings.Repeat("k", 20)}
	if len(files) == 1 && files[0].Name == name {
		info["length"] = files[0].Size
	} else {
		var list []any
		for _, f := range files {
			list = append(list, map[string]any{"length": f.Size, "path": []any{f.Name}})
		}
		info["files"] = list
	}
	sum := sha1.Sum(bencode(info)) //nolint:gosec // the v1 info hash
	return bencode(map[string]any{"announce": "https://tracker.invalid/announce", "info": info}), hex.EncodeToString(sum[:])
}

// FileKey is the key Decypharr.FileKeys takes for an uploaded file.
func FileKey(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func bencode(v any) []byte {
	var b bytes.Buffer
	var enc func(v any)
	enc = func(v any) {
		switch x := v.(type) {
		case int:
			fmt.Fprintf(&b, "i%de", x)
		case int64:
			fmt.Fprintf(&b, "i%de", x)
		case string:
			fmt.Fprintf(&b, "%d:%s", len(x), x)
		case []any:
			b.WriteByte('l')
			for _, e := range x {
				enc(e)
			}
			b.WriteByte('e')
		case map[string]any:
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			b.WriteByte('d')
			for _, k := range keys {
				enc(k)
				enc(x[k])
			}
			b.WriteByte('e')
		}
	}
	enc(v)
	return b.Bytes()
}
