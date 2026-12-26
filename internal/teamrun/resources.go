package teamrun

import (
	"fmt"
	"net"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// 资源协调 (需求 43, 第 6 步): what the members of the AI teams share on
// this Mac is handed out by AgentRelay, without a model.
//
//   - At most MaxRunning members work at once; the others wait in Ready's
//     order (先做 first).
//   - Every dispatch gets its own band of PortsPerRun local ports (free when
//     it starts, nothing listening on them), named in AGENTRELAY_PORTS and
//     in its prompt: no member takes another's port, or one a tunnel to
//     production holds.
//   - A kind of device (iOS simulator, Android, HarmonyOS) is one member's
//     at a time: its first command for one holds the kind until the
//     dispatch ends; another member's command for it is declined with who
//     holds it.
//   - The local database (本地库协调): the same, for the database clients,
//     the database containers and the migration tools: one member at a
//     time runs SQL, migrations or resets on this Mac's local databases,
//     so one's migration or reset does not pull the data out from under
//     another's test.

// MaxRunning is how many team tasks run at once.
const MaxRunning = 3

// The ports handed out: bands of PortsPerRun from PortBase, MaxBands of them.
const (
	PortBase    = 18100
	PortsPerRun = 10
	MaxBands    = 40
)

// resources is what the dispatches of one runner share.
type resources struct {
	mu      sync.Mutex
	bands   map[int]int64     // band → run
	devices map[string]holder // device kind → who holds it
	// free reports whether a port can be listened on (nothing holds it);
	// tests replace it.
	free func(port int) bool
	// base is the first port (PortBase; the generation on trial, another
	// process, hands out the bands after these).
	base int
}

type holder struct {
	run  int64
	code string // the task's code, for the refusal
}

func newResources() *resources {
	return &resources{bands: map[int]int64{}, devices: map[string]holder{}, free: portFree, base: PortBase}
}

// portFree reports whether nothing listens on port, on the loopback and on
// every address (a tunnel listens on 127.0.0.1 only, a server often on *).
func portFree(port int) bool {
	for _, addr := range []string{"127.0.0.1", ""} {
		l, err := net.Listen("tcp", net.JoinHostPort(addr, strconv.Itoa(port)))
		if err != nil {
			return false
		}
		l.Close()
	}
	return true
}

// ports hands run a band of ports whose every port is free; ok is false
// when none is.
func (r *resources) ports(run int64) (first int, ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for b := 0; b < MaxBands; b++ {
		if _, taken := r.bands[b]; taken {
			continue
		}
		start, all := r.base+b*PortsPerRun, true
		for p := start; p < start+PortsPerRun && all; p++ {
			all = r.free(p)
		}
		if all {
			r.bands[b] = run
			return start, true
		}
	}
	return 0, false
}

// release gives back what run holds: its ports and its devices.
func (r *resources) release(run int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for b, h := range r.bands {
		if h == run {
			delete(r.bands, b)
		}
	}
	for k, h := range r.devices {
		if h.run == run {
			delete(r.devices, k)
		}
	}
}

// device holds the device kinds command uses for run; busy names the kind
// another run holds and that run's task ("" when run may go on).
func (r *resources) device(run int64, code, command string) (kind, busy string) {
	kinds := deviceKinds(command)
	if len(kinds) == 0 {
		return "", ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, k := range kinds {
		if h, ok := r.devices[k]; ok && h.run != run {
			return k, h.code
		}
	}
	for _, k := range kinds {
		r.devices[k] = holder{run: run, code: code}
	}
	return "", ""
}

// Device kinds.
const (
	DeviceIOS     = "iOS 模拟器"
	DeviceAndroid = "安卓模拟器或真机"
	DeviceOHOS    = "鸿蒙模拟器或真机"
	DeviceLocalDB = "本机的数据库"
)

var (
	iosRE     = regexp.MustCompile(`(^|[\s;&|(/])(xcrun\s+simctl|simctl|axe)\s`)
	androidRE = regexp.MustCompile(`(^|[\s;&|(/])(adb|emulator)(\s|$)`)
	ohosRE    = regexp.MustCompile(`(^|[\s;&|(/])hdc(\s|$)`)
	// flutter run / install / drive, and flutter-ohos.sh doing one: a
	// device of the kind its target names, every kind when it names none.
	flutterRE = regexp.MustCompile(`(^|[\s;&|(/])(flutter|flutter-ohos\.sh)\s+(run|install|drive)\b`)
	// The local database: a client (mysql, psql, mongosh, redis-cli …), a
	// database container started, stopped or entered, or a migration tool.
	// Only at the start of a command (after ; && | or sudo …): 「grep mysql」
	// is no client.
	dbClientRE  = regexp.MustCompile(`(^|[;&|(]\s*|\s(sudo|time|exec|xargs|nohup)\s+|/bin/)(mysql|mysqladmin|mysqldump|mariadb|psql|pg_dump|pg_restore|createdb|dropdb|mongosh|mongo|mongorestore|redis-cli|clickhouse-client)(\s|$)`)
	dbDockerRE  = regexp.MustCompile(`(^|[;&|(]\s*)docker(\s+compose|-compose)?\s+(exec|run|up|down|restart|start|stop|rm)\b[^;&|]*(mysql|maria|postgres|pg|redis|mongo|db\b|database)`)
	dbMigrateRE = regexp.MustCompile(`(^|[;&|(]\s*)(flyway|liquibase|alembic\s+(upgrade|downgrade)|(npx\s+)?prisma\s+(migrate|db)|goose\s|dbmate|sqlx\s+migrate|(bin/)?(rails|rake)\s+db:|python3?\s+manage\.py\s+(migrate|flush|loaddata))|flyway:(migrate|clean|repair)`)
)

// deviceKinds are the kinds of device command uses, sorted.
func deviceKinds(command string) []string {
	set := map[string]bool{}
	if iosRE.MatchString(command) {
		set[DeviceIOS] = true
	}
	if androidRE.MatchString(command) {
		set[DeviceAndroid] = true
	}
	if ohosRE.MatchString(command) {
		set[DeviceOHOS] = true
	}
	if dbClientRE.MatchString(command) || dbDockerRE.MatchString(command) || dbMigrateRE.MatchString(command) {
		set[DeviceLocalDB] = true
	}
	if flutterRE.MatchString(command) {
		low := strings.ToLower(command)
		switch {
		case strings.Contains(low, "flutter-ohos") || strings.Contains(low, "ohos") || strings.Contains(low, "harmony"):
			set[DeviceOHOS] = true
		case strings.Contains(low, "iphone") || strings.Contains(low, "ipad") || strings.Contains(low, "ios") || strings.Contains(low, "simulator"):
			set[DeviceIOS] = true
		case strings.Contains(low, "android") || strings.Contains(low, "emulator-"):
			set[DeviceAndroid] = true
		default:
			set[DeviceIOS], set[DeviceAndroid], set[DeviceOHOS] = true, true, true
		}
	}
	var out []string
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// portsPrompt tells the member its ports.
func portsPrompt(first int) string {
	return fmt.Sprintf("\n\n## 本机端口\n要在本机起服务（后端、网页、调试服务器）时，只用 %d–%d 这 %d 个端口（环境变量 AGENTRELAY_PORTS 里也有）。别的端口可能是别的成员或用户的，甚至连着生产环境，不要用。",
		first, first+PortsPerRun-1, PortsPerRun)
}

// msgDeviceBusy is the refusal of a command for a device another member holds.
const msgDeviceBusy = "这一步没有执行：%s 正被 %s 用着。模拟器、真机和本机的数据库，一样一次只给一个成员用。先做用不着它的部分，过几分钟再试；还是用不了，就在报告里写明哪一步要它、没能做。"
