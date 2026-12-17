package podutil

import (
	"fmt"
	"path"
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
	_, hash, ok := strings.Cut(path.Base(queuePath), "_")
	return ok && hash == fmt.Sprintf("%016X", xxhash.Sum64String(remoteWriteURL))
}
