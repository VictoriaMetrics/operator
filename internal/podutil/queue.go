package podutil

import (
	"fmt"
	"net/url"
	"path"
	"strconv"
	"strings"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/flagutil"
	"github.com/cespare/xxhash/v2"
)

const (
	// PersistentQueueMetricName is the size of data pending at the on-disk queue of vmagent and vlagent.
	PersistentQueueMetricName = "vm_persistentqueue_bytes_pending"
	// PersistentQueueMetricLabel is the label containing the hash of remote write URL.
	PersistentQueueMetricLabel = "path"
)

func RemoteWriteQueuePath(extraArgs map[string]string, idx int) string {
	value := extraArgs["remoteWrite.queuePath"]
	if value == "" || idx < 0 {
		return ""
	}
	// parse the value the same way as vmagent does, it may contain quoted paths with commas
	var paths flagutil.ArrayString
	_ = paths.Set(value)
	if idx >= len(paths) {
		return ""
	}
	return paths[idx]
}

// IsPersistentQueueForURL returns true if queuePath is the on-disk queue of vmagent or vlagent for the given remoteWriteURL.
//
// customQueuePaths are -remoteWrite.queuePath values set for remoteWriteURL, there could be two values if the queue path was changed.
// If not set, vmagent and vlagent generate the queue path as <-remoteWrite.tmpDataPath>/persistent-queue/<idx>_<hash>,
// where hash is xxhash of remoteWriteURL without query params and fragment,
// see https://github.com/VictoriaMetrics/VictoriaMetrics/blob/fc3164346c8060938ba5da9bb04f7ae658e44c7f/app/vmagent/remotewrite/remotewrite.go#L939-L950,
// https://github.com/VictoriaMetrics/VictoriaLogs/blob/fb1c5a4baf3adab5573b658ca5f45fdb6c3d3421/app/vlagent/remotewrite/remotewrite.go#L222-L227
func IsPersistentQueueForURL(queuePath, remoteWriteURL string, customQueuePaths ...string) bool {
	for _, customQueuePath := range customQueuePaths {
		if customQueuePath != "" && queuePath == customQueuePath {
			return true
		}
	}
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
