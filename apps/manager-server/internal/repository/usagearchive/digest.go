package usagearchive

import (
	"hash"
	"io"
	"strconv"
)

// AppendEventDigest is the ordered event identity encoding shared by the
// archive writer, archive verifier and read-only price activation guard.
func AppendEventDigest(digest hash.Hash, eventID int64, eventHash string) {
	_, _ = io.WriteString(digest, strconv.FormatInt(eventID, 10))
	_, _ = digest.Write([]byte{0})
	_, _ = io.WriteString(digest, eventHash)
	_, _ = digest.Write([]byte{'\n'})
}
