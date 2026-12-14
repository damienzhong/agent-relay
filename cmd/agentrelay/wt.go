package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"agentrelay/internal/app"
	"agentrelay/internal/control"
	"agentrelay/internal/wt"
)

const wtUsage = `用法：
  agentrelay wt sites                         登记过的站点
  agentrelay wt status [站点...]              各站点登录还在不在
  agentrelay wt text  <站点> [路径]           页面正文
  agentrelay wt shot  <站点> [路径] [--full]  截图，打印图片路径
  agentrelay wt fetch [-X 方法] [-d 数据] [-H '名字: 值'] <站点> [路径]
                                              带登录态调接口
  都接受 --data-dir <目录>（或环境变量 AGENTRELAY_DATA_DIR）
写操作会先找主人确认（手机任务发确认卡片，电脑上弹确认框），命令等到主人回复
退出码：0 成功；2 命令写错或站点没登记；3 不允许或主人没同意；4 登录失效；5 专用 Chrome 没能启动；6 访问不到；7 没有打开「工作站点」`

// parseWT reads `agentrelay wt` arguments; the data directory flag may be
// anywhere.
func parseWT(args []string) (wt.Request, string, error) {
	var req wt.Request
	var dataDir string
	var pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		next := func() (string, error) {
			if i+1 >= len(args) {
				return "", errors.New(a + " 后面要跟一个值")
			}
			i++
			return args[i], nil
		}
		var err error
		switch {
		case a == "--data-dir":
			dataDir, err = next()
		case strings.HasPrefix(a, "--data-dir="):
			dataDir = strings.TrimPrefix(a, "--data-dir=")
		case a == "-X" || a == "--method":
			req.Method, err = next()
		case a == "-d" || a == "--data":
			req.Data, err = next()
		case a == "-H" || a == "--header":
			var h string
			h, err = next()
			req.Headers = append(req.Headers, h)
		case a == "--full":
			req.Full = true
		case a == "-h" || a == "--help":
			return req, "", errors.New("help")
		case strings.HasPrefix(a, "-") && len(a) > 1:
			return req, "", errors.New("不认识的参数：" + a)
		default:
			pos = append(pos, a)
		}
		if err != nil {
			return req, "", err
		}
	}
	if len(pos) == 0 {
		return req, "", errors.New("缺少命令")
	}
	req.Cmd, pos = pos[0], pos[1:]
	switch req.Cmd {
	case "sites":
		if len(pos) > 0 {
			return req, "", errors.New("sites 不带参数")
		}
	case "status":
		req.Sites = pos
	case "text", "shot", "fetch":
		if len(pos) < 1 || len(pos) > 2 {
			return req, "", errors.New(req.Cmd + " 要写站点，可以再写一个路径")
		}
		req.Site = pos[0]
		if len(pos) == 2 {
			req.Path = pos[1]
		}
		if req.Cmd != "fetch" && (req.Method != "" || req.Data != "" || len(req.Headers) > 0) {
			return req, "", errors.New("-X、-d、-H 只用于 fetch")
		}
		if req.Cmd != "shot" && req.Full {
			return req, "", errors.New("--full 只用于 shot")
		}
	default:
		return req, "", errors.New("不认识的命令：" + req.Cmd)
	}
	return req, dataDir, nil
}

// cmdWT is `agentrelay wt`: the work sites through the background.
func (c *cli) cmdWT(args []string) int {
	req, flagDir, err := parseWT(args)
	if err != nil {
		if err.Error() != "help" {
			c.errorf("%v\n", err)
		}
		c.errorf("%s\n", wtUsage)
		return wt.ExitUsage
	}
	dir, err := app.DataDir(flagDir, c.getenv)
	if err != nil {
		c.errorf("错误：%v\n", err)
		return wt.ExitUsage
	}
	body, _ := json.Marshal(req)
	ctx, cancel := context.WithTimeout(context.Background(), control.MaxWTWait+15*time.Second)
	defer cancel()
	r, err := control.Call(ctx, app.ControlSocket(dir), control.Request{Op: control.OpWT, WT: body})
	if err != nil {
		if errors.Is(err, control.ErrNotRunning) {
			c.errorf("AgentRelay 的后台没在运行：请主人打开 AgentRelay。\n")
		} else {
			c.errorf("agentrelay wt：%v\n", err)
		}
		return wt.ExitBrowser
	}
	var out wt.Reply
	if err := json.Unmarshal(r.WT, &out); err != nil {
		c.errorf("agentrelay wt：后台的回复看不懂\n")
		return wt.ExitBrowser
	}
	if out.Code == wt.ExitOK {
		c.printf("%s\n", out.Text)
	} else {
		c.errorf("%s\n", out.Text)
	}
	return out.Code
}
