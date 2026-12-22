package podutil

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIsPersistentQueueForURL(t *testing.T) {
	f := func(queuePath, remoteWriteURL string, expected bool) {
		t.Helper()
		assert.Equal(t, expected, IsPersistentQueueForURL(queuePath, remoteWriteURL))
	}

	vmCluster := "http://vminsert-dist-zone-a.default.svc:8480/insert/multitenant/prometheus/api/v1/write"
	f("/tmp/vmagent-remotewrite-data/persistent-queue/1_805578B8EE929AC6", vmCluster, true)
	f("/tmp/vmagent-remotewrite-data/persistent-queue/2_751AFE51C57CFA7C", "http://vminsert-dist-zone-b.default.svc.cluster.local.:8480/prefix/insert/multitenant/prometheus/api/v1/write", true)
	f("/tmp/vmagent-remotewrite-data/persistent-queue/3_FF21993E5D22F10F", "http://vmsingle-dist-zone-c.default.svc:8428/api/v1/write", true)
	f("/tmp/vlagent-remotewrite-data/persistent-queue/1_FBA8242EAB574D1F", "http://vlinsert-dist-zone-a.default.svc:9481/insert/multitenant/native", true)

	// index doesn't matter
	f("/tmp/vmagent-remotewrite-data/persistent-queue/12_805578B8EE929AC6", vmCluster, true)

	// queue of another URL
	f("/tmp/vmagent-remotewrite-data/persistent-queue/2_751AFE51C57CFA7C", vmCluster, false)

	// query params and fragment don't affect the hash
	f("/tmp/vmagent-remotewrite-data/persistent-queue/1_805578B8EE929AC6", vmCluster+"?extra_label=zone=a#fragment", true)

	// custom -remoteWrite.tmpDataPath with underscores
	f("/var/my_super_dir/persistent-queue/1_805578B8EE929AC6", vmCluster, true)
	f("/var/my_super_dir/", vmCluster, false)
	f("/var/my_805578B8EE929AC6", vmCluster, false)

	f("/data/my_queue", vmCluster, false)
	f("/data/queue", vmCluster, false)
	f("", vmCluster, false)
}
