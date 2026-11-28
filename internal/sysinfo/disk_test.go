package sysinfo

import "testing"

func TestDisk(t *testing.T) {
	d, err := Disk(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if d.TotalBytes <= 0 || d.FreeBytes < 0 || d.FreeBytes > d.TotalBytes || d.ID == "" {
		t.Errorf("implausible usage %+v", d)
	}
}

func TestDiskSameFilesystem(t *testing.T) {
	dir := t.TempDir()
	a, _ := Disk(dir)
	b, _ := Disk(dir + "/.")
	if a.ID != b.ID {
		t.Errorf("same directory, different ids: %q %q", a.ID, b.ID)
	}
}
