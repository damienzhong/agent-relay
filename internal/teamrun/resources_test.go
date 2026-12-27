package teamrun

import (
	"strings"
	"testing"
)

// The kinds of device a command uses.
func TestDeviceKinds(t *testing.T) {
	for cmd, want := range map[string]string{
		"xcrun simctl install booted build/Runner.app":             DeviceIOS,
		"cd app && axe tap -x 1 -y 2 --udid X":                     DeviceIOS,
		"adb -s emulator-5554 install app.apk":                     DeviceAndroid,
		"hdc -t 127.0.0.1:5555 install -r a.hap":                   DeviceOHOS,
		"flutter run -d iPhone":                                    DeviceIOS,
		"flutter install -d emulator-5554":                         DeviceAndroid,
		"tools/ohos/flutter-ohos.sh run":                           DeviceOHOS,
		"flutter run":                                              DeviceIOS + "," + DeviceAndroid + "," + DeviceOHOS,
		"flutter build ios --simulator && go test ./...":           "",
		"grep -r adbcode . ; echo simctl-free; ls hdcx":            "",
		"mysql -h127.0.0.1 -P3307 -uroot huiying -e 'select 1'":    DeviceLocalDB,
		"docker exec huiying-mysql mysql -e 'show tables'":         DeviceLocalDB,
		"docker compose up -d mysql":                               DeviceLocalDB,
		"cd server && mvn -q flyway:migrate":                       DeviceLocalDB,
		"npx prisma migrate dev":                                   DeviceLocalDB,
		"python manage.py migrate":                                 DeviceLocalDB,
		"psql -c 'truncate t' && adb install a.apk":                DeviceAndroid + "," + DeviceLocalDB,
		"grep -rn mysql internal/ ; cat docs/db/migrate.md | head": "",
		"go test ./internal/store/...":                             "",
	} {
		if got := strings.Join(deviceKinds(cmd), ","); got != want {
			t.Errorf("%q: %q, want %q", cmd, got, want)
		}
	}
}

// A kind of device is one run's until it ends; ports come in free bands.
func TestResources(t *testing.T) {
	r := newResources()
	held := map[int]bool{18103: true} // something listens on one port of the first band
	r.free = func(p int) bool { return !held[p] }

	if first, ok := r.ports(1); !ok || first != PortBase+PortsPerRun {
		t.Fatalf("run 1 ports %d %v", first, ok)
	}
	if first, ok := r.ports(2); !ok || first != PortBase+2*PortsPerRun {
		t.Fatalf("run 2 ports %d %v", first, ok)
	}
	if kind, who := r.device(1, "T-1", "xcrun simctl boot X"); who != "" {
		t.Fatalf("first use %s %s", kind, who)
	}
	if _, who := r.device(1, "T-1", "xcrun simctl install booted a.app"); who != "" {
		t.Fatal("the holder again")
	}
	if kind, who := r.device(2, "T-2", "flutter run -d iPhone"); kind != DeviceIOS || who != "T-1" {
		t.Fatalf("busy %q %q", kind, who)
	}
	if _, who := r.device(2, "T-2", "adb install a.apk"); who != "" {
		t.Fatal("another kind is free")
	}
	if _, who := r.device(3, "T-3", "go test ./..."); who != "" {
		t.Fatal("no device")
	}
	r.release(1)
	if _, who := r.device(2, "T-2", "xcrun simctl install booted a.app"); who != "" {
		t.Fatal("released")
	}
	if first, ok := r.ports(3); !ok || first != PortBase+PortsPerRun {
		t.Fatalf("band given back %d %v", first, ok)
	}
	if p := portsPrompt(18110); !strings.Contains(p, "18110–18119") || !strings.Contains(p, "AGENTRELAY_PORTS") {
		t.Fatalf("prompt %q", p)
	}
}
