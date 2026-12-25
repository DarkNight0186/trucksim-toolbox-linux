package main

import (
	"bufio"
	_ "embed"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

//go:embed window/window
var windowProgram []byte

// pageWindow is the program's own window. Without GTK 4 and WebKitGTK 6 on the PC a browser shows the same page.
type pageWindow struct {
	mu     sync.Mutex
	in     io.WriteCloser // nil while no window is open
	url    string
	broken bool
	closed func()
}

// memoryFile holds a program without writing it to disk.
func memoryFile(name string, content []byte) (*os.File, error) {
	n, err := syscall.BytePtrFromString(name)
	if err != nil {
		return nil, err
	}
	const sysMemfdCreate, closeOnExec = 319, 1 // x86-64
	fd, _, e := syscall.Syscall(sysMemfdCreate, uintptr(unsafe.Pointer(n)), closeOnExec, 0)
	if e != 0 {
		return nil, e
	}
	f := os.NewFile(fd, name)
	if _, err := f.Write(content); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func (w *pageWindow) isOpen() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.in != nil
}

// show opens the window or brings it to the front.
func (w *pageWindow) show(token string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.in != nil {
		fmt.Fprintf(w.in, "show %s\n", strings.Map(func(r rune) rune {
			if r < 33 || r > 126 {
				return -1
			}
			return r
		}, token))
		return
	}
	if w.broken {
		openBrowser(w.url)
		return
	}
	if err := w.start(token); err != nil {
		w.giveUp(err.Error())
	}
}

func (w *pageWindow) giveUp(why string) {
	w.broken = true
	logf("no window of its own (%s); using the browser instead", why)
	openBrowser(w.url)
}

func (w *pageWindow) start(token string) error {
	program, err := memoryFile("toolbox-window", windowProgram)
	if err != nil {
		return err
	}
	defer program.Close()
	cmd := exec.Command("/proc/self/fd/3", w.url)
	cmd.ExtraFiles = []*os.File{program}
	cmd.Env = os.Environ()
	if token != "" {
		cmd.Env = append(cmd.Env, "XDG_ACTIVATION_TOKEN="+token, "DESKTOP_STARTUP_ID="+token)
	}
	var problems strings.Builder
	cmd.Stderr = &problems
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	w.in = in
	go func() {
		ready := false
		for lines := bufio.NewScanner(out); lines.Scan(); {
			ready = ready || lines.Text() == "ready"
		}
		err := cmd.Wait()
		w.mu.Lock()
		w.in = nil
		if !ready {
			lines := strings.Split(strings.TrimSpace(problems.String()), "\n")
			w.giveUp(strings.TrimSpace(fmt.Sprint(lines[len(lines)-1])))
			w.mu.Unlock()
			return
		}
		w.mu.Unlock()
		if err != nil {
			logf("the window ended by itself (%v)", err)
		}
		w.closed()
	}()
	return nil
}

// openBrowser prefers a browser window without tabs and address bar.
func openBrowser(url string) {
	for _, b := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "brave-browser", "microsoft-edge"} {
		if p, err := exec.LookPath(b); err == nil && launch(p, "--app="+url) == nil {
			return
		}
	}
	if err := launch("xdg-open", url); err != nil {
		logf("open this page in a browser: %s", url)
	}
}

func launch(name string, args ...string) error {
	c := exec.Command(name, args...)
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // closing the terminal must not close the browser
	err := c.Start()
	if err == nil {
		go c.Wait()
	}
	return err
}

// ---- starting with the desktop ----

func autostartFile() string {
	return filepath.Join(filepath.Dir(configDir()), "autostart", appID+".desktop")
}

func startsWithDesktop() bool { return existing(autostartFile()) != "" }

func setStartWithDesktop(on bool) error {
	if !on {
		if err := os.Remove(autostartFile()); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	quoted := strings.NewReplacer(`\`, `\\\\`, `"`, `\\"`, "`", "\\\\`", "$", `\\$`, "%", "%%").Replace(self)
	text := "[Desktop Entry]\nType=Application\nName=TruckSim Toolbox recorder\nComment=Records your deliveries in ETS2 and ATS\nIcon=" + appID + "\nExec=\"" + quoted + "\" run --background\nTerminal=false\nNoDisplay=true\n"
	return writeAtomically(autostartFile(), []byte(text))
}
