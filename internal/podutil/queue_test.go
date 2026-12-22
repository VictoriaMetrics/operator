package podutil

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIsPersistentQueueForURL(t *testing.T) {
	f := func(queuePath, remoteWriteURL, customQueuePath string, expected bool) {
		t.Helper()
		assert.Equal(t, expected, IsPersistentQueueForURL(queuePath, remoteWriteURL, customQueuePath))
	}

	vmcluster := "http://vminsert-dist-zone-a.default.svc:8480/insert/multitenant/prometheus/api/v1/write"
	f("/tmp/vmagent-remotewrite-data/persistent-queue/1_805578B8EE929AC6", vmcluster, "", true)
	f("/tmp/vmagent-remotewrite-data/persistent-queue/2_751AFE51C57CFA7C", "http://vminsert-dist-zone-b.default.svc.cluster.local.:8480/prefix/insert/multitenant/prometheus/api/v1/write", "", true)
	f("/tmp/vmagent-remotewrite-data/persistent-queue/3_FF21993E5D22F10F", "http://vmsingle-dist-zone-c.default.svc:8428/api/v1/write", "", true)
	f("/tmp/vlagent-remotewrite-data/persistent-queue/1_FBA8242EAB574D1F", "http://vlinsert-dist-zone-a.default.svc:9481/insert/multitenant/native", "", true)

	// index doesn't matter
	f("/tmp/vmagent-remotewrite-data/persistent-queue/12_805578B8EE929AC6", vmcluster, "", true)

	// queue of another URL
	f("/tmp/vmagent-remotewrite-data/persistent-queue/2_751AFE51C57CFA7C", vmcluster, "", false)

	// query params and fragment don't affect the hash
	f("/tmp/vmagent-remotewrite-data/persistent-queue/1_805578B8EE929AC6", vmcluster+"?extra_label=zone=a#fragment", "", true)

	// custom -remoteWrite.tmpDataPath
	f("/var/my_super_dir/persistent-queue/1_805578B8EE929AC6", vmcluster, "", true)
	f("/var/my_super_dir/", vmcluster, "", false)
	f("/var/my_805578B8EE929AC6", vmcluster, "", false)

	f("/data/my_queue", vmcluster, "", false)
	f("/data/queue", vmcluster, "", false)
	f("", vmcluster, "", false)
	f("/data/my_queue", vmcluster, "/data/my_queue", true)

	// -remoteWrite.queuePath of another URL
	f("/data/other_queue", vmcluster, "/data/my_queue", false)
	f("/data/queue", vmcluster, "/data/queue/", false)
	f("", vmcluster, "/data/my_queue", false)

	// -remoteWrite.queuePath=/data/my_queue was just set, before vmagent was using the default tmpDataPath, so an old pod still uses the generated queue path.
	// The old pod is still sending data from it, so it still matches by the URL hash.
	f("/tmp/vmagent-remotewrite-data/persistent-queue/1_805578B8EE929AC6", vmcluster, "/data/my_queue", true)
}

func TestRemoteWriteQueuePath(t *testing.T) {
	f := func(extraArgs map[string]string, idx int, expected string) {
		t.Helper()
		assert.Equal(t, expected, RemoteWriteQueuePath(extraArgs, idx))
	}

	f(nil, 0, "")
	f(map[string]string{"remoteWrite.tmpDataPath": "/tmp"}, 0, "")
	f(map[string]string{"remoteWrite.queuePath": "/data/q1,/data/q2"}, 0, "/data/q1")
	f(map[string]string{"remoteWrite.queuePath": "/data/q1,/data/q2"}, 1, "/data/q2")

	// quoted paths
	f(map[string]string{"remoteWrite.queuePath": `"/data/q1","/data/q2"`}, 1, "/data/q2")
	f(map[string]string{"remoteWrite.queuePath": `'/data/q1,a',/data/q2`}, 0, "/data/q1,a")
	f(map[string]string{"remoteWrite.queuePath": `'/data/q1,a',/data/q2`}, 1, "/data/q2")
}
