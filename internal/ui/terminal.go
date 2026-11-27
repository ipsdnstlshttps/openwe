package ui

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/chzyer/readline"
)

type Handler func(context.Context, string) (string, bool)
type StatusFeed interface{ ConnectionStatus() (string, string) }

const plainPrompt = "  \x1b[38;2;146;152;165m>" + Reset + " "

// Observe transitions while the plain command loop waits on stdin. The
// controller records them for /logs, and the demo advances on status reads.
func observePlainStatus(ctx context.Context, stop <-chan struct{}, feed StatusFeed) {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-stop:
			return
		case <-ticker.C:
			if ctx.Err() != nil {
				return
			}
			feed.ConnectionStatus()
		}
	}
}

func Run(ctx context.Context, handle Handler, feed StatusFeed) error {
	if !readline.DefaultIsTerminal() {
		output := os.Stdout
		if demo, ok := feed.(interface{ IsDemo() bool }); ok && demo.IsDemo() {
			fmt.Fprintln(output, "Демо Openwe")
		}
		initialState, _ := feed.ConnectionStatus()
		fmt.Fprint(output, DashboardBanner(initialState))
		done := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			observePlainStatus(ctx, done, feed)
		}()
		go func() {
			select {
			case <-ctx.Done():
				os.Stdin.Close()
			case <-done:
			}
		}()
		defer func() { close(done); wg.Wait() }()
		err := runPlain(ctx, os.Stdin, output, func(ctx context.Context, line string) (string, bool) {
			if command := strings.TrimSpace(line); command == "/help" || command == "/puff" || command == "/" {
				return strings.Join(helpLines(feed), "\n") + "\n", false
			}
			return handle(ctx, line)
		})
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	return runTea(ctx, handle, feed)
}

func historyCommand(line string) string {
	fields := strings.Fields(line)
	command := strings.Join(fields, " ")
	if command == "/" {
		return command
	}
	for _, entry := range commandRegistry {
		if command == entry.Name {
			return command
		}
	}
	return ""
}

func runPlain(ctx context.Context, in io.Reader, out io.Writer, handle Handler) error {
	reader := bufio.NewScanner(in)
	reader.Buffer(make([]byte, 4096), 64*1024)
	for {
		if ctx.Err() != nil {
			return nil
		}
		fmt.Fprint(out, plainPrompt)
		if !reader.Scan() {
			fmt.Fprintln(out, Reset)
			return reader.Err()
		}
		line := reader.Text()
		result, exit := handle(ctx, line)
		if result != "" {
			fmt.Fprint(out, result)
		}
		if exit {
			return nil
		}
	}
}
