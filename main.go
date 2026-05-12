package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// ---------- Styles ----------
var (
	titleStyle    = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#FF6B6B")).MarginLeft(2)
	subtitleStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("#4ECDC4")).MarginLeft(2)
	infoStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("#95E1D3")).MarginLeft(2)
	dimStyle      = lipgloss.NewStyle().Foreground(lipgloss.Color("#666666")).MarginLeft(2)
	controlsStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("#F7FFF7")).MarginLeft(2)
	errorStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("#FF0000")).MarginLeft(2)
)

// ---------- Domain ----------
type Track struct {
	URL string
}

type model struct {
	conn       net.Conn
	playlist   []Track
	currentIdx int
	status     string
	title      string
	duration   float64
	position   float64
	err        error
	width      int
	height     int
}

// ---------- Messages ----------
type mpvReadyMsg struct {
	conn net.Conn
}

type mpvLineMsg string

type errMsg struct {
	err error
}

// ---------- Playlist ----------
var defaultPlaylist = []Track{
	{URL: "https://www.youtube.com/watch?v=YmQ7jRgf4f0"},
	{URL: "https://www.youtube.com/watch?v=jfKfPfyJRdk"},
}

// ---------- Entrypoint ----------
func main() {
	playlist := defaultPlaylist
	if len(os.Args) > 1 {
		playlist = make([]Track, 0, len(os.Args)-1)
		for _, u := range os.Args[1:] {
			playlist = append(playlist, Track{URL: u})
		}
	}
	if len(playlist) == 0 {
		fmt.Fprintln(os.Stderr, "usage: ytmusic <youtube-url>...")
		os.Exit(1)
	}

	p := tea.NewProgram(initialModel(playlist), tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "fatal: %v\n", err)
		os.Exit(1)
	}
}

func initialModel(pl []Track) model {
	return model{
		playlist: pl,
		status:   "starting",
		title:    "",
	}
}

// ---------- Bubble Tea ----------
func (m model) Init() tea.Cmd {
	return connectMpv(m.playlist)
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		switch msg.String() {
		case "q", "ctrl+c":
			if m.conn != nil {
				sendCommand(m.conn, []interface{}{"quit"})
				m.conn.Close()
			}
			return m, tea.Quit

		case " ":
			if m.conn != nil {
				sendCommand(m.conn, []interface{}{"cycle", "pause"})
			}

		case "n", "right":
			if m.conn != nil {
				sendCommand(m.conn, []interface{}{"playlist-next"})
				m.status = "loading"
				m.title = ""
				m.duration = 0
				m.position = 0
			}

		case "p", "left":
			if m.conn != nil {
				sendCommand(m.conn, []interface{}{"playlist-prev"})
				m.status = "loading"
				m.title = ""
				m.duration = 0
				m.position = 0
			}
		}

	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height

	case mpvReadyMsg:
		m.conn = msg.conn
		m.status = "loading"
		return m, m.readMpv()

	case mpvLineMsg:
		var event struct {
			Event string          `json:"event"`
			Name  string          `json:"name"`
			Data  json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal([]byte(msg), &event); err == nil {
			switch event.Event {
			case "property-change":
				switch event.Name {
				case "media-title":
					var t string
					if json.Unmarshal(event.Data, &t) == nil {
						m.title = t
					}
				case "pause":
					var paused bool
					if json.Unmarshal(event.Data, &paused) == nil {
						if paused {
							m.status = "paused"
						} else {
							m.status = "playing"
						}
					}
				case "playlist-pos":
					if string(event.Data) != "null" {
						var pos float64
						if json.Unmarshal(event.Data, &pos) == nil && pos >= 0 {
							m.currentIdx = int(pos)
						}
					}
				case "duration":
					if string(event.Data) != "null" {
						var d float64
						if json.Unmarshal(event.Data, &d) == nil {
							m.duration = d
						}
					}
				case "playback-time":
					if string(event.Data) != "null" {
						var p float64
						if json.Unmarshal(event.Data, &p) == nil {
							m.position = p
						}
					}
				}
			case "start-file":
				m.status = "loading"
				m.title = ""
				m.duration = 0
				m.position = 0
			case "end-file":
				m.status = "loading"
			}
		}
		return m, m.readMpv()

	case errMsg:
		m.err = msg.err
		m.status = "error"
	}

	return m, nil
}

func (m model) View() string {
	if m.err != nil {
		return "\n" + errorStyle.Render(fmt.Sprintf("Error: %v", m.err)) +
			"\n\n" + dimStyle.Render("Press q to quit.") + "\n"
	}

	var b strings.Builder
	b.WriteString("\n")
	b.WriteString(titleStyle.Render("♫  YT Music TUI") + "\n")
	b.WriteString(dimStyle.Render(strings.Repeat("─", 50)) + "\n\n")

	// Now playing
	nowPlaying := "Loading..."
	if m.title != "" {
		nowPlaying = m.title
	}

	icon := "⏹"
	switch m.status {
	case "playing":
		icon = "▶"
	case "paused":
		icon = "⏸"
	case "loading":
		icon = "⏳"
	}

	b.WriteString(subtitleStyle.Render(fmt.Sprintf("%s  %s", icon, nowPlaying)) + "\n")
	b.WriteString(dimStyle.Render(fmt.Sprintf("   Track %d / %d", m.currentIdx+1, len(m.playlist))) + "\n")

	// Progress bar
	if m.duration > 0 {
		prog := int((m.position / m.duration) * 30)
		if prog < 0 {
			prog = 0
		}
		if prog > 30 {
			prog = 30
		}
		bar := "[" + strings.Repeat("█", prog) + strings.Repeat("░", 30-prog) + "]"
		times := fmt.Sprintf("%s / %s", formatTime(m.position), formatTime(m.duration))
		b.WriteString(infoStyle.Render(fmt.Sprintf("   %s %s", bar, times)) + "\n")
	}

	b.WriteString("\n")
	b.WriteString(controlsStyle.Render("Controls") + "\n")
	b.WriteString(dimStyle.Render("  space     play / pause") + "\n")
	b.WriteString(dimStyle.Render("  n / →     next track") + "\n")
	b.WriteString(dimStyle.Render("  p / ←     previous track") + "\n")
	b.WriteString(dimStyle.Render("  q         quit") + "\n")

	return b.String()
}

// ---------- MPV IPC ----------
func connectMpv(playlist []Track) tea.Cmd {
	return func() tea.Msg {
		socket := filepath.Join(os.TempDir(), "ytmusic-mpv.sock")
		_ = os.Remove(socket)

		cmd := exec.Command("mpv",
			"--no-video",
			"--input-ipc-server="+socket,
			"--idle",
			"--force-window=no",
			"--really-quiet",
		)
		if err := cmd.Start(); err != nil {
			return errMsg{err: fmt.Errorf("failed to start mpv (is it installed?): %w", err)}
		}

		// Wait for mpv to create the socket
		var conn net.Conn
		for i := 0; i < 30; i++ {
			time.Sleep(200 * time.Millisecond)
			var err error
			conn, err = net.Dial("unix", socket)
			if err == nil {
				break
			}
		}
		if conn == nil {
			return errMsg{err: fmt.Errorf("timed out connecting to mpv IPC socket")}
		}

		// Observe properties
		sendCommand(conn, []interface{}{"observe_property", 1, "media-title"})
		sendCommand(conn, []interface{}{"observe_property", 2, "pause"})
		sendCommand(conn, []interface{}{"observe_property", 3, "playlist-pos"})
		sendCommand(conn, []interface{}{"observe_property", 4, "duration"})
		sendCommand(conn, []interface{}{"observe_property", 5, "playback-time"})

		// Load playlist
		for i, tr := range playlist {
			mode := "append"
			if i == 0 {
				mode = "append-play"
			}
			sendCommand(conn, []interface{}{"loadfile", tr.URL, mode})
		}

		return mpvReadyMsg{conn: conn}
	}
}

func sendCommand(conn net.Conn, args []interface{}) {
	b, _ := json.Marshal(map[string]interface{}{"command": args})
	_, _ = conn.Write(append(b, '\n'))
}

func (m model) readMpv() tea.Cmd {
	return func() tea.Msg {
		if m.conn == nil {
			return nil
		}
		r := bufio.NewReader(m.conn)
		line, err := r.ReadString('\n')
		if err != nil {
			return errMsg{err: fmt.Errorf("mpv connection lost: %w", err)}
		}
		return mpvLineMsg(strings.TrimSpace(line))
	}
}

func formatTime(sec float64) string {
	if sec < 0 {
		return "0:00"
	}
	h := int(sec) / 3600
	m := (int(sec) % 3600) / 60
	s := int(sec) % 60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%d:%02d", m, s)
}