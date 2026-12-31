package diagnostic

import (
	"strings"
	"testing"
	"time"
)

func TestRing(t *testing.T) {
	var r Ring
	n := time.Now()
	for i := 0; i < 365; i++ {
		r.Push(Sample{At: n.Add(time.Duration(i) * time.Second * 5)})
	}
	a := r.Before()
	if len(a) != 360 || !a[0].At.Equal(n.Add(25*time.Second)) {
		t.Fatal("wrong sample window")
	}
	r.Push(Sample{})
	if !a[0].At.Equal(n.Add(25 * time.Second)) {
		t.Fatal("snapshot overwritten")
	}
}
func TestVolumeEvidence(t *testing.T) {
	s := Sample{Free: map[string]uint64{"C:": 123, "D:": 20 << 30}}
	if x := Diagnose(s, `D:\test.exe`, 1); !strings.Contains(x, "原因未知") || strings.Contains(x, "空间紧张") {
		t.Fatal(x)
	}
	if x := Diagnose(s, `C:\test.exe`, 1); !strings.Contains(x, "空间紧张") || !strings.Contains(x, "原因未知") {
		t.Fatal(x)
	}
	if x := Diagnose(s, `C:\test.exe`, 0xc0000005); !strings.Contains(x, "访问冲突") {
		t.Fatal(x)
	}
}
func TestWindowsSample(t *testing.T) {
	var s Sampler
	s.Sample()
	time.Sleep(time.Millisecond * 100)
	sample := s.Sample()
	if sample.At.IsZero() || sample.Physical == 0 || sample.CommitLimit == 0 || len(sample.Free) == 0 || sample.CPU < 0 || sample.CPU > 100 {
		t.Fatal(sample)
	}
}
