package podutil

import (
	"fmt"
	"net/url"
	"path"
	"strconv"
	"strings"

	"github.com/cespare/xxhash/v2"
)

const (
	// PersistentQueueMetricName is the size of data pending at the on-disk queue of vmagent and vlagent.
	PersistentQueueMetricName = "vm_persistentqueue_bytes_pending"
	// PersistentQueueMetricLabel is the label containing the hash of remote write URL.
	PersistentQueueMetricLabel = "path"
)

// IsPersistentQueueForURL returns true if queuePath is the on-disk queue of vmagent or vlagent for the given remoteWriteURL.
func IsPersistentQueueForURL(queuePath, remoteWriteURL string) bool {
	idx, hash, ok := strings.Cut(path.Base(queuePath), "_")
	if !ok {
		return false
	}
	if _, err := strconv.ParseUint(idx, 10, 64); err != nil {
		return false
	}
	u, err := url.Parse(remoteWriteURL)
	if err != nil {
		return false
	}
	u.RawQuery = ""
	u.Fragment = ""
	return hash == fmt.Sprintf("%016X", xxhash.Sum64String(u.String()))
}
