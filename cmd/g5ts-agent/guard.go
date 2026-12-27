package main

import (
	"log"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"syscall"
	"time"
)

// guardEnv marks the child, so that a copied command line cannot nest guards.
const guardEnv = "G5TS_AGENT_GUARDED=1"

// guard runs the agent as a child process and removes the datapath whenever the child ends in
// any way other than a clean stop. procd gives up on a service after repeated crashes and never
// calls service_stopped in that case, so without the guard the tunnel, rules and iptables chains
// would stay behind unattended.
//
// The other direction is covered by Pdeathsig: when the guard itself is killed, the child gets
// SIGTERM and removes the datapath on its regular way out.
type guard struct {
	cmd     *exec.Cmd
	cleanup func() error
	retry   time.Duration // pause between cleanup attempts
	stop    <-chan os.Signal
}

func (g *guard) run() int {
	// Pdeathsig is tied to the THREAD that starts the child: keep this goroutine on it.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	g.cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
	if err := g.cmd.Start(); err != nil {
		log.Printf("guard: %v", err)
		return 1
	}
	done := make(chan error, 1)
	go func() { done <- g.cmd.Wait() }()
	for {
		select {
		case s := <-g.stop:
			_ = g.cmd.Process.Signal(s)
		case err := <-done:
			if err == nil {
				return 0 // regular end, the agent has removed its datapath itself
			}
			log.Printf("guard: agent ended unexpectedly (%v), removing the datapath", err)
			for i := 0; i < 3; i++ {
				if i > 0 {
					time.Sleep(g.retry)
				}
				if err = g.cleanup(); err == nil {
					log.Printf("guard: datapath removed")
					return 1 // procd decides about the restart
				}
				log.Printf("guard: cleanup: %v", err)
			}
			return 1
		}
	}
}

// runGuarded starts this program again with the same arguments.
func runGuarded(cleanup func() error) int {
	stop := make(chan os.Signal, 2)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)
	c := exec.Command("/proc/self/exe", os.Args[1:]...)
	c.Args[0] = os.Args[0]
	c.Env = append(os.Environ(), guardEnv)
	c.Stdout, c.Stderr = os.Stdout, os.Stderr
	return (&guard{cmd: c, cleanup: cleanup, retry: 2 * time.Second, stop: stop}).run()
}

func guarded() bool { return os.Getenv("G5TS_AGENT_GUARDED") == "1" }
