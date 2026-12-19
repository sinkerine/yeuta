package api

import "testing"

func TestPhaseOneDefaults(t *testing.T) {
	if got := DefaultSort(); got.By != "captured" || got.Desc {
		t.Fatalf("grid sort = %+v", got)
	}
	for _, setting := range []struct{ got, want [3]int }{
		{[3]int{MinSettleSeconds, DefaultSettleSeconds, MaxSettleSeconds}, [3]int{1, 2, 60}},
		{[3]int{MinRescanMinutes, DefaultRescanMinutes, MaxRescanMinutes}, [3]int{1, 15, 1440}},
		{[3]int{MinFolderTargetPhotos, DefaultFolderTargetPhotos, MaxFolderTargetPhotos}, [3]int{1, 1000, 10000}},
		{[3]int{1, DefaultSearchPageSize, MaxSearchPageSize}, [3]int{1, 50, 500}},
	} {
		if setting.got != setting.want {
			t.Errorf("min/default/max = %v, want %v", setting.got, setting.want)
		}
	}
	if DefaultFolderRecursive {
		t.Fatal("folder target recurses by default")
	}
}
