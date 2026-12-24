// modavd-remote is the remote access module of ModAVD (https://github.com/ModAVD/ModAVD): with it, phones that are not in
// the same network as the computer can view its instances. It is not part of ModAVD and there is no download: build it from
// this source and import the file in ModAVD's manager. See README.md.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"time"

	"golang.org/x/sys/windows"

	"github.com/ModAVD/ModAVDRemote/internal/manager"
	"github.com/ModAVD/ModAVDRemote/internal/node"
	"github.com/ModAVD/ModAVDRemote/internal/settings"
)

const usage = `modavd-remote <command>

  login [--name modavd]   sign in to your Tailscale account (once, before the import)
                          登录你的 Tailscale 账号（导入前做一次）
  public on|off           allow connections from the internet, or not (off by default)
                          是否允许从公网连接（默认不允许）
  status                  what is set
                          查看设置
  logout                  leave your Tailscale network and delete the key on this computer
                          退出网络，并删除此电脑上的密钥
  version

The manager runs "serve" by itself.  管理器会自行运行 serve。
`

func main() {
	if err := command(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "modavd-remote:", err)
		os.Exit(1)
	}
}

var errUsage = errors.New("unknown command, see: modavd-remote help")

func command(args []string) error {
	if len(args) == 0 {
		args = []string{"help"}
	}
	dir, err := settings.UserDir()
	if err != nil {
		return err
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	switch args[0] {
	case "serve":
		version := flags.Int("interface", 0, "")
		public := flags.Bool("public", false, "")
		if err := flags.Parse(args[1:]); err != nil || flags.NArg() > 0 {
			return errUsage
		}
		if *version != manager.Interface {
			return fmt.Errorf("the manager speaks interface %d, this module %d", *version, manager.Interface)
		}
		var mode uint32
		if windows.GetConsoleMode(windows.Handle(os.Stdin.Fd()), &mode) == nil {
			return errors.New(`"serve" is run by ModAVD's manager`)
		}
		return serve(dir, *public, os.Stdin, os.Stdout, os.Stderr)
	case "login":
		name := flags.String("name", "", "")
		if err := flags.Parse(args[1:]); err != nil || flags.NArg() > 0 {
			return errUsage
		}
		return login(dir, *name)
	case "public":
		if len(args) != 2 || args[1] != "on" && args[1] != "off" {
			return errUsage
		}
		return setPublic(dir, args[1] == "on")
	}
	if len(args) > 1 {
		return errUsage
	}
	switch args[0] {
	case "logout":
		return logout(dir)
	case "status":
		return show(dir)
	case "version":
		fmt.Println(manager.Mark)
		return nil
	case "help", "-h", "--help", "/?":
		fmt.Print(usage)
		return nil
	}
	return errUsage
}

func lock(dir settings.Dir) (func(), error) {
	unlock, err := dir.Lock()
	if errors.Is(err, settings.ErrInUse) {
		return nil, errors.New("the module is running: turn off remote access in ModAVD's manager first / 模块正在运行，请先在管理器中关闭远程访问")
	}
	return unlock, err
}

func login(dir settings.Dir, name string) error {
	set, err := dir.Load()
	if err != nil {
		return err
	}
	if name != "" {
		if !settings.ValidName(name) {
			return errors.New("a name has small letters, digits and - only, 42 at most")
		}
		set.Name = name
	}
	unlock, err := lock(dir)
	if err != nil {
		return err
	}
	defer unlock()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	n, err := node.Start(dir.Node(), set.Name)
	if err != nil {
		return err
	}
	defer n.Close()
	fmt.Println("Connecting … / 正在连接……")
	done := errors.New("done")
	ctx, end := context.WithCancelCause(ctx)
	defer end(nil)
	shown := ""
	err = n.Watch(ctx, func(state node.State, page string) {
		switch {
		case state == node.Running:
			end(done)
		case state == node.NeedsLogin && page != "" && page != shown:
			shown = page
			fmt.Println("\nOpen this page in a browser and sign in / 在浏览器中打开此网页并登录：\n\n  " + page + "\n")
		}
	})
	if context.Cause(ctx) != done {
		if ctx.Err() != nil {
			return errors.New("canceled / 已取消")
		}
		return err
	}
	set.Ready = true
	if err := dir.Save(set); err != nil {
		return err
	}
	fmt.Printf("Signed in. The address of this computer is %s.\n已登录，此电脑的地址是 %[1]s。\n", n.Address())
	return nil
}

func logout(dir settings.Dir) error {
	unlock, err := lock(dir)
	if err != nil {
		return err
	}
	defer unlock()
	set, err := dir.Load()
	if err == nil && set.Ready {
		err = leave(dir, set)
	}
	// the key goes in any case; when Tailscale could not be told, the device can still be deleted on its page
	if gone := dir.Forget(); gone != nil && !errors.Is(gone, os.ErrNotExist) {
		return gone
	}
	if err != nil {
		return fmt.Errorf("the key was deleted here, but Tailscale could not be told: delete the device on its page as well / 此电脑上的密钥已删除，但未能通知 Tailscale，请在其网页上删除此设备: %w", err)
	}
	fmt.Println("Signed out. / 已退出。")
	return nil
}

func leave(dir settings.Dir, set settings.Settings) error {
	n, err := node.Start(dir.Node(), set.Name)
	if err != nil {
		return err
	}
	defer n.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return n.Logout(ctx)
}

func setPublic(dir settings.Dir, on bool) error {
	unlock, err := lock(dir)
	if err != nil {
		return err
	}
	defer unlock()
	set, err := dir.Load()
	if err != nil {
		return err
	}
	set.Public = on
	if err := dir.Save(set); err != nil {
		return err
	}
	if !on {
		fmt.Println("Connections from the internet are not allowed. / 不允许从公网连接。")
		return nil
	}
	fmt.Print(strings.TrimLeft(`
Connections from the internet are allowed here. They also have to be allowed in ModAVD's manager.
Anyone will be able to open the pairing page, and the name of this device will be in the public log of certificates.
此处已允许从公网连接，还需要在管理器中允许。
之后任何人都可以打开配对页，并且此设备的名称会出现在公开的证书记录中。
`, "\n"))
	return nil
}

func show(dir settings.Dir) error {
	set, err := dir.Load()
	if err != nil {
		return err
	}
	fmt.Printf("folder: %s\nname: %s\nsigned in: %t\ninternet: %t\n", dir, set.Name, set.Ready, set.Public)
	return nil
}
