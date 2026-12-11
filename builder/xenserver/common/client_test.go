package common

import (
	"slices"
	"testing"

	xenapi "github.com/terra-farm/go-xen-api-client"
)

func TestCompareUserdevice(t *testing.T) {
	recs := []xenapi.VBDRecord{{Userdevice: "10"}, {Userdevice: "2"}, {Userdevice: "0"}, {Userdevice: "1"}}
	slices.SortStableFunc(recs, compareUserdevice)

	var got []string
	for _, r := range recs {
		got = append(got, r.Userdevice)
	}
	if want := []string{"0", "1", "2", "10"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
