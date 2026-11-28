package sysinfo

import "testing"

func TestDisk(t *testing.T) {
	d, err := Disk(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if d.TotalBytes <= 0 || d.FreeBytes < 0 || d.FreeBytes > d.TotalBytes {
		t.Errorf("implausible usage %+v", d)
	}
}
