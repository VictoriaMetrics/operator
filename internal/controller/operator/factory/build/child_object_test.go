package build

import (
	"testing"

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	vmv1beta1 "github.com/VictoriaMetrics/operator/api/operator/v1beta1"
)

func TestChildObjects_KeepOldestDuplicate(t *testing.T) {
	type user struct {
		name      string
		createdAt int64
	}
	f := func(users []user, wantValid string, wantBroken []string) {
		t.Helper()
		var objs []*vmv1beta1.VMUser
		var nsn []string
		for _, u := range users {
			objs = append(objs, &vmv1beta1.VMUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:              u.name,
					Namespace:         "default",
					CreationTimestamp: metav1.Unix(u.createdAt, 0),
				},
				Spec: vmv1beta1.VMUserSpec{BearerToken: ptr.To("token")},
			})
			nsn = append(nsn, "default/"+u.name)
		}
		co := NewChildObjects("vmuser", objs, nsn)
		co.ForEachCollectSkipInvalid(func(_ *vmv1beta1.VMUser) error { return nil })

		if assert.Len(t, co.valid, 1) {
			assert.Equal(t, wantValid, co.valid[0].Name)
			assert.Empty(t, co.valid[0].Status.CurrentSyncError)
		}
		var gotBroken []string
		for _, o := range co.Broken() {
			gotBroken = append(gotBroken, o.Name)
			assert.Contains(t, o.Status.CurrentSyncError, "has duplicate id")
		}
		assert.Equal(t, wantBroken, gotBroken)
	}

	// the oldest object is the first by name
	f([]user{{"a", 100}, {"b", 200}}, "a", []string{"b"})

	// the oldest object is the last by name
	f([]user{{"a", 200}, {"b", 100}}, "b", []string{"a"})

	// the oldest object is in the middle
	f([]user{{"a", 300}, {"b", 100}, {"c", 200}}, "b", []string{"a", "c"})

	// the same creation time, the first by name is kept
	f([]user{{"a", 100}, {"b", 100}}, "a", []string{"b"})
}
