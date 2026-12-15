package setup

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// InstallSource is a pinned official release for one-click install (R2.1,
// design 第 3 步): the file at URL must have SHA256; it is unpacked into
// tools/<executor>/<version>/ and the executable inside must report
// Version. PATH and shell profiles are never touched.
type InstallSource struct {
	Version string `json:"version"`
	URL     string `json:"url"`
	SHA256  string `json:"sha256"` // hex digest of the downloaded file
	Format  string `json:"format"` // "binary", "tar.gz" or "zip"
	// Member is the executable's path inside the archive; for "binary"
	// the download is the executable.
	Member string `json:"member,omitempty"`
}

// Offered reports whether the source can be installed: a verified version,
// an official (HTTPS) or loopback URL and a SHA-256 to check.
func (src InstallSource) Offered(exec string) bool {
	return src.check(exec) == nil
}

func (src InstallSource) check(exec string) error {
	if !isVerified(exec, src.Version) {
		return errors.New("version not verified")
	}
	u, err := url.Parse(src.URL)
	if err != nil || u.Host == "" {
		return errors.New("no download URL")
	}
	if u.Scheme != "https" {
		host := u.Hostname()
		if ip := net.ParseIP(host); u.Scheme != "http" || ip == nil || !ip.IsLoopback() {
			return errors.New("download URL is not HTTPS")
		}
	}
	if b, err := hex.DecodeString(src.SHA256); err != nil || len(b) != sha256.Size {
		return errors.New("no SHA-256 to check")
	}
	switch src.Format {
	case "binary":
	case "tar.gz", "zip":
		if src.Member == "" || !validArchiveName(src.Member) {
			return errors.New("no executable named in the archive")
		}
	default:
		return errors.New("unknown format")
	}
	return nil
}

// DefaultInstall are the official sources of the verified versions. The
// SHA-256 values are copied from the official releases when a release is
// cut (task 21); without them one-click install is not offered, and the
// page keeps 「我自己装」 and 「重新检测」.
func DefaultInstall() map[string]InstallSource {
	return map[string]InstallSource{
		Codex: {Version: "0.174.0", Format: "tar.gz", Member: "codex-aarch64-apple-darwin",
			URL: "https://github.com/openai/codex/releases/download/rust-v0.174.0/codex-aarch64-apple-darwin.tar.gz"},
		Kiro: {Version: "3.8.2", Format: "zip", Member: "kiro-cli"},
	}
}

// officialInstallPage is 「我自己装」.
func officialInstallPage(exec string) string {
	if exec == Kiro {
		return "https://kiro.dev/docs/cli/installation/"
	}
	if exec == Claude {
		return "https://code.claude.com/docs/en/setup"
	}
	return "https://github.com/openai/codex/releases/tag/rust-v" + verifiedVersion(Codex)
}

func (s *Service) installSource(exec string) (InstallSource, bool) {
	srcs := s.cfg.Install
	if srcs == nil {
		srcs = DefaultInstall()
	}
	src, ok := srcs[exec]
	return src, ok && src.Offered(exec)
}

// maxDownload bounds a download (kiro-cli 3.8.2 is about 440MB).
const maxDownload = 2 << 30

var installLabels = [][2]string{
	{"download", "从官网下载"},
	{"hash", "核对 SHA-256"},
	{"unpack", "装到 AgentRelay 的目录"},
	{"version", "能正常启动，版本可用"},
}

// Install downloads, checks and installs exec. The result has one item per
// stage; on any failure nothing is left in tools/.
func (s *Service) Install(ctx context.Context, exec string) (Result, string) {
	labels := append([][2]string(nil), installLabels...)
	res := func(upTo int, st Status, code string) Result {
		r := Result{At: s.nowMs(), Items: chain(labels, upTo, st, code)}
		r.Items[0].Label = "从官网下载 " + verifiedVersion(exec)
		r.Items[2].Detail = "不改 PATH，不改 shell 配置"
		return r
	}
	src, ok := s.installSource(exec)
	if !ok {
		return res(0, Fail, "install_not_offered"), ""
	}
	root := filepath.Join(s.toolsDir(), exec)
	if err := os.MkdirAll(root, 0o700); err != nil {
		return res(2, Fail, "install_failed"), ""
	}
	tmp, sum, err := s.download(ctx, root, src.URL)
	if err != nil {
		s.logf("install %s: download: %v", exec, err)
		return res(0, Fail, "download_failed"), ""
	}
	defer os.Remove(tmp)
	if !strings.EqualFold(sum, src.SHA256) {
		s.logf("install %s: SHA-256 mismatch, not installed", exec)
		return res(1, Fail, "hash_mismatch"), ""
	}
	stage := filepath.Join(root, ".staging-"+randHex(6))
	defer os.RemoveAll(stage)
	member := src.Member
	if src.Format == "binary" {
		member = binName(exec)
	}
	if err := unpack(src.Format, tmp, stage, member); err != nil {
		s.logf("install %s: unpack: %v", exec, err)
		return res(2, Fail, "unpack_failed"), ""
	}
	bin := filepath.Join(stage, filepath.FromSlash(member))
	if err := os.Chmod(bin, 0o755); err != nil {
		return res(2, Fail, "unpack_failed"), ""
	}
	if v, err := s.readVersion(ctx, exec, bin); err != nil || v != src.Version {
		return res(3, Fail, "version_mismatch"), ""
	}
	dest := filepath.Join(root, src.Version)
	if _, err := os.Lstat(dest); err == nil {
		old := filepath.Join(root, ".old-"+randHex(6))
		if err := os.Rename(dest, old); err != nil {
			return res(2, Fail, "install_failed"), ""
		}
		defer os.RemoveAll(old)
	}
	if err := os.Rename(stage, dest); err != nil {
		return res(2, Fail, "install_failed"), ""
	}
	installed := filepath.Join(dest, filepath.FromSlash(member))
	if filepath.Base(installed) != binName(exec) && filepath.Dir(installed) == dest {
		// A top-level executable gets the CLI's name, so detection finds it
		// under tools/<executor>/<version>/<name>.
		named := filepath.Join(dest, binName(exec))
		if err := os.Rename(installed, named); err == nil {
			installed = named
		}
	}
	_ = s.state.update(func(p *persisted) {
		if p.Chosen == nil {
			p.Chosen = map[string]string{}
		}
		p.Chosen[exec] = installed
	})
	return Result{At: s.nowMs(), Items: chain(labels, len(labels), Pass, "")}, installed
}

// download writes url to a temporary file in dir and returns its SHA-256.
func (s *Service) download(ctx context.Context, dir, rawURL string) (string, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", "", err
	}
	resp, err := s.cfg.HTTPClient.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	f, err := os.CreateTemp(dir, ".download-*")
	if err != nil {
		return "", "", err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, maxDownload+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && n > maxDownload {
		err = errors.New("download too large")
	}
	if err != nil {
		os.Remove(f.Name())
		return "", "", err
	}
	return f.Name(), hex.EncodeToString(h.Sum(nil)), nil
}

// unpack puts the download into dir: the file itself for "binary" (named
// member), or the regular files and directories of the archive. Links,
// absolute names and names with ".." are refused.
func unpack(format, file, dir, member string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	switch format {
	case "binary":
		in, err := os.Open(file)
		if err != nil {
			return err
		}
		defer in.Close()
		return writeFile(filepath.Join(dir, member), in, 0o755)
	case "tar.gz":
		f, err := os.Open(file)
		if err != nil {
			return err
		}
		defer f.Close()
		gz, err := gzip.NewReader(f)
		if err != nil {
			return err
		}
		tr := tar.NewReader(gz)
		for {
			h, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return err
			}
			name := strings.TrimPrefix(h.Name, "./")
			if name == "" || name == "." {
				continue
			}
			if !validArchiveName(name) {
				return fmt.Errorf("unsafe name in archive")
			}
			target := filepath.Join(dir, filepath.FromSlash(name))
			switch h.Typeflag {
			case tar.TypeDir:
				if err := os.MkdirAll(target, 0o700); err != nil {
					return err
				}
			case tar.TypeReg:
				if err := writeFile(target, tr, os.FileMode(h.Mode)&0o755|0o600); err != nil {
					return err
				}
			default:
				return fmt.Errorf("archive entry of type %c refused", h.Typeflag)
			}
		}
	case "zip":
		zr, err := zip.OpenReader(file)
		if err != nil {
			return err
		}
		defer zr.Close()
		for _, zf := range zr.File {
			name := strings.TrimPrefix(zf.Name, "./")
			if !validArchiveName(strings.TrimSuffix(name, "/")) {
				return fmt.Errorf("unsafe name in archive")
			}
			target := filepath.Join(dir, filepath.FromSlash(name))
			mode := zf.Mode()
			switch {
			case mode.IsDir():
				if err := os.MkdirAll(target, 0o700); err != nil {
					return err
				}
			case mode.IsRegular():
				rc, err := zf.Open()
				if err != nil {
					return err
				}
				err = writeFile(target, rc, mode.Perm()&0o755|0o600)
				rc.Close()
				if err != nil {
					return err
				}
			default:
				return errors.New("archive entry that is not a file or directory refused")
			}
		}
	default:
		return errors.New("unknown format")
	}
	fi, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(member)))
	if err != nil || !fi.Mode().IsRegular() {
		return errors.New("the archive has no executable at the expected path")
	}
	return nil
}

func writeFile(target string, r io.Reader, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, io.LimitReader(r, maxDownload))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// validArchiveName reports whether name is a clean relative slash path inside the
// archive root.
func validArchiveName(name string) bool {
	if name == "" || strings.HasPrefix(name, "/") || strings.Contains(name, "\\") || strings.ContainsRune(name, 0) {
		return false
	}
	clean := path.Clean(name)
	return clean == name && clean != "." && clean != ".." && !strings.HasPrefix(clean, "../")
}

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}
