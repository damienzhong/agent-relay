package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// assetsFolder is where the DingTalk icon, the preview image and the card
// template are put for the owner: the file chooser of a web page cannot go
// into an .app, so they are copied out.
const assetsFolder = "AgentRelay 钉钉素材"

// revealAssets is dingtalksetup.Config.RevealAssets: it copies the files
// (paths relative to the app's Resources) to ~/Downloads/<assetsFolder> and
// shows them in Finder. When the copy fails (Downloads is not allowed to the
// background, a full disk) the files are shown where they are, inside the
// app, so the owner can still drag them out.
func revealAssets(home string) func(ctx context.Context, rels []string) error {
	return func(ctx context.Context, rels []string) error {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		if exe, err = filepath.EvalSymlinks(exe); err != nil {
			return err
		}
		res := filepath.Join(filepath.Dir(exe), "..", "Resources")
		if _, err := os.Stat(filepath.Join(res, "assets")); err != nil {
			return errors.New("找不到 AgentRelay.app 里的图标和模板。要用「应用程序」里的 AgentRelay.app 打开引导页，用脚本装的版本不带这些文件")
		}
		files, err := stageAssets(res, filepath.Join(home, "Downloads", assetsFolder), rels)
		if err != nil {
			// Show them in place instead of failing.
			files = files[:0]
			for _, r := range rels {
				files = append(files, filepath.Join(res, filepath.FromSlash(r)))
			}
		}
		if out, err := exec.CommandContext(ctx, "/usr/bin/open", append([]string{"-R"}, files...)...).CombinedOutput(); err != nil {
			return fmt.Errorf("打不开 Finder：%v %s", err, strings.TrimSpace(string(out)))
		}
		return nil
	}
}

// stageAssets copies the files rels (slash paths below res, no ".." and no
// absolute paths) into dest and returns the copies. A file keeps its name,
// readable by anyone like any download.
func stageAssets(res, dest string, rels []string) ([]string, error) {
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return nil, err
	}
	var out []string
	for _, r := range rels {
		clean := filepath.Clean(filepath.FromSlash(r))
		if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return nil, fmt.Errorf("app: asset %q is outside the resources", r)
		}
		to := filepath.Join(dest, filepath.Base(clean))
		if err := copyFile(filepath.Join(res, clean), to); err != nil {
			return nil, err
		}
		out = append(out, to)
	}
	return out, nil
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(to), ".agentrelay-*")
	if err != nil {
		return err
	}
	_, err = io.Copy(tmp, in)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp.Name(), 0o644)
	}
	if err == nil {
		err = os.Rename(tmp.Name(), to)
	}
	if err != nil {
		os.Remove(tmp.Name())
	}
	return err
}
