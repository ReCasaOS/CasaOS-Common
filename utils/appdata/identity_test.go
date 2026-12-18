package appdata

import (
	"strings"
	"testing"
)

const mountFixture = "1 0 8:1 / / rw - ext4 /dev/sda1 rw\n" +
	"2 1 8:2 / /media/my\\040ssd rw - ext4 /dev/sdb1 rw\n" +
	"3 1 0:23 / /DATA/AppData ro - tmpfs tmpfs ro\n" +
	"4 3 8:2 /apps /DATA/AppData rw - ext4 /dev/sdb1 rw\n"

func TestMountIdentity(t *testing.T) {
	mapping := Mapping{Root: "/media/my ssd/apps", MountPoint: "/media/my ssd", FilesystemUUID: "abcdef01-1234-5678-abcd-0123456789ab", FilesystemType: "ext4"}
	physical := Object{MountID: 2, Device: "8:2", Inode: 500}
	logical := Object{MountID: 4, Device: "8:2", Inode: 500}
	disk := DeviceIdentity{Device: "8:2", UUID: mapping.FilesystemUUID}
	for _, tc := range []struct {
		name, table       string
		disks             []DeviceIdentity
		physical, logical Object
		want              Reason
	}{
		{"valid", mountFixture, []DeviceIdentity{disk}, physical, logical, ""},
		{"root only", strings.SplitN(mountFixture, "\n", 2)[0] + "\n", []DeviceIdentity{disk}, physical, logical, DeviceMissing},
		{"wrong UUID", mountFixture, []DeviceIdentity{{Device: disk.Device, UUID: "12345678-4321-1234-abcd-0123456789ab"}}, physical, logical, WrongDevice},
		{"missing disk", strings.Replace(mountFixture, "2 1 8:2 / /media/my\\040ssd rw - ext4 /dev/sdb1 rw\n", "", 1), []DeviceIdentity{disk}, physical, logical, DeviceMissing},
		{"duplicate UUID", mountFixture, []DeviceIdentity{disk, {Device: "8:3", UUID: disk.UUID}}, physical, logical, WrongDevice},
		{"other inode", mountFixture, []DeviceIdentity{disk}, physical, Object{MountID: 4, Device: "8:2", Inode: 501}, WrongDevice},
		{"physical readonly", strings.Replace(mountFixture, "ssd rw", "ssd ro", 1), []DeviceIdentity{disk}, physical, logical, ReadOnly},
		{"logical readonly", strings.Replace(mountFixture, "/apps /DATA/AppData rw", "/apps /DATA/AppData ro", 1), []DeviceIdentity{disk}, physical, logical, ReadOnly},
		{"unguarded", strings.Replace(mountFixture, "3 1 0:23 / /DATA/AppData ro - tmpfs tmpfs ro\n", "", 1), []DeviceIdentity{disk}, physical, logical, UnsupportedStack},
		{"extra alias", mountFixture + "5 1 8:2 / /mnt/other rw - ext4 /dev/sdb1 rw\n", []DeviceIdentity{disk}, physical, logical, UnsupportedStack},
		{"nested", mountFixture + "5 4 8:3 / /DATA/AppData/sub rw - ext4 /dev/sdc rw\n", []DeviceIdentity{disk}, physical, logical, UnsupportedStack},
		{"wrong root", strings.Replace(mountFixture, "8:2 /apps /DATA", "8:2 /other /DATA", 1), []DeviceIdentity{disk}, physical, logical, WrongDevice},
		{"guard writable", strings.Replace(mountFixture, "/DATA/AppData ro - tmpfs tmpfs ro", "/DATA/AppData rw - tmpfs tmpfs rw", 1), []DeviceIdentity{disk}, physical, logical, UnsupportedStack},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mounts, err := ParseMountInfo(strings.NewReader(tc.table))
			if err != nil {
				t.Fatal(err)
			}
			if reason := VerifyMounts(mapping, mounts, tc.disks, tc.physical, tc.logical, 3); reason != tc.want {
				t.Fatalf("got %q, want %q", reason, tc.want)
			}
		})
	}
}

func TestInvalidMountInfo(t *testing.T) {
	for _, raw := range []string{"", "1 0 8:1 / / rw\n", strings.Replace(mountFixture, "\\040", "\\999", 1), mountFixture + strings.SplitN(mountFixture, "\n", 2)[0] + "\n"} {
		if _, err := ParseMountInfo(strings.NewReader(raw)); err == nil {
			t.Errorf("accepted invalid mountinfo %q", raw)
		}
	}
}

func TestClassify(t *testing.T) {
	m := Mapping{Root: "/media/my ssd/apps", MountPoint: "/media/my ssd"}
	mounts, err := ParseMountInfo(strings.NewReader(mountFixture + "5 1 8:2 /apps /mnt/alias rw - ext4 /dev/sdb1 rw\n"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path string
		want Relation
	}{
		{"/DATA", Ancestor}, {"/DATA/AppData", Root}, {"/DATA/AppData/app", Descendant},
		{"/DATA/AppData-old", Unrelated}, {"/DATA/Media", Unrelated},
		{"/media/my ssd", Ancestor}, {"/media/my ssd/apps", Root},
		{"/mnt/alias", Root}, {"/mnt/alias/app", Descendant},
		{"/mnt", Ancestor}, {"/", Ancestor},
		{"/media/my ssd/apps-old", Unrelated},
	} {
		got, err := ClassifyResolved(m, mounts, tc.path)
		if err != nil || got != tc.want {
			t.Errorf("%s: %v %v, want %v", tc.path, got, err, tc.want)
		}
	}
	for _, invalid := range []string{"/DATA/AppData/", "/DATA/AppData/../AppData", "DATA/AppData"} {
		if _, err := ClassifyResolved(m, mounts, invalid); err == nil {
			t.Errorf("accepted unnormalized candidate %q", invalid)
		}
	}
}
