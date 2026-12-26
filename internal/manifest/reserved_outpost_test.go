package manifest

import (
	"strings"
	"testing"
)

func TestValidate_OutpostArchiveNameIsReserved(t *testing.T) {
	s := &Service{Name: OutpostArchiveName, Runtime: "process", Binary: "/bin/true", Port: 9999, Storage: "/tmp/x"}
	var found bool
	for _, err := range s.validateWith(Options{}) {
		if strings.Contains(err.Error(), "reserved") {
			found = true
		}
	}
	if !found {
		t.Errorf("a service named %q validated", OutpostArchiveName)
	}
}
