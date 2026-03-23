# rollup-remote TUI Architecture

A terminal-based control panel for managing distributed rollup infrastructure across isolated servers.

## Overview

`rollup-remote` provides a unified interface to:
- Connect to all rollup servers via SSH (one-time YubiKey auth at startup)
- Monitor status of tunnels and services across all nodes
- Start/stop/restart components remotely
- Aggregate and tail logs from all servers
- Execute commands on specific or all servers

## Core Design

### SSH Connection Management

```text
┌─────────────────────────────────────────────────────────────────┐
│                     rollup-remote TUI                            │
│                                                                  │
│  ┌──────────────────────────────────────────────────────────┐   │
│  │                  SSH Agent (YubiKey)                      │   │
│  │                                                           │   │
│  │  Authenticates once at startup, maintains connections     │   │
│  └──────────────────────────────────────────────────────────┘   │
│                              │                                   │
│         ┌────────────────────┼────────────────────┐             │
│         │                    │                    │             │
│         ▼                    ▼                    ▼             │
│  ┌─────────────┐     ┌─────────────┐     ┌─────────────┐        │
│  │  Sequencer  │     │   Batcher   │     │ Experimenter│        │
│  │  Connection │     │  Connection │     │  Connection │        │
│  │             │     │             │     │             │        │
│  │ - Status    │     │ - Status    │     │ - Status    │        │
│  │ - Logs      │     │ - Logs      │     │ - Logs      │        │
│  │ - Commands  │     │ - Commands  │     │ - Commands  │        │
│  └─────────────┘     └─────────────┘     └─────────────┘        │
│                                                                  │
└─────────────────────────────────────────────────────────────────┘
```

### UI Layout

```text
┌─────────────────────────────────────────────────────────────────┐
│  rollup-remote                                     [q]uit [?]help│
├─────────────────────────────────────────────────────────────────┤
│                                                                  │
│  ┌─ Servers ────────────────────────────────────────────────┐   │
│  │  [1] sequencer    ● RUNNING   tunnels: 1/1   cpu: 45%    │   │
│  │  [2] batcher      ● RUNNING   tunnels: 2/2   cpu: 12%    │   │
│  │  [3] experimenter ○ STOPPED   tunnels: 0/2   cpu: --     │   │
│  └──────────────────────────────────────────────────────────┘   │
│                                                                  │
│  ┌─ Services (sequencer) ───────────────────────────────────┐   │
│  │  rollup-node      ● RUNNING   uptime: 2d 4h   mem: 1.2GB │   │
│  │  autossh-rskj1    ● RUNNING   port: 4444                  │   │
│  └──────────────────────────────────────────────────────────┘   │
│                                                                  │
│  ┌─ Logs (sequencer) ───────────────────────────────────────┐   │
│  │  14:32:01 [INFO] Derived block #1234 from L1 #5678       │   │
│  │  14:32:03 [INFO] Sequenced block #1235                   │   │
│  │  14:32:05 [INFO] Derived block #1235 from L1 #5679       │   │
│  │  ...                                                      │   │
│  └──────────────────────────────────────────────────────────┘   │
│                                                                  │
│  Commands: [s]tart  s[t]op  [r]estart  [l]ogs  she[l]l          │
└─────────────────────────────────────────────────────────────────┘
```

### Component Architecture

```go
// cmd/rollup-remote/remote/
├── main.go           // CLI entrypoint
├── config.go         // Configuration loading
├── model.go          // Bubble Tea TUI model
├── ssh.go            // SSH connection management
├── server.go         // Server abstraction
├── tunnel.go         // Tunnel status monitoring
├── service.go        // Service (tmux session) management
├── logs.go           // Log streaming
└── views/
    ├── servers.go    // Server list view
    ├── services.go   // Service detail view
    └── logs.go       // Log viewer
```

## Key Types

```go
// Config defines the remote infrastructure configuration
type Config struct {
    Servers []ServerConfig `toml:"servers"`
}

type ServerConfig struct {
    Name     string   `toml:"name"`      // e.g., "sequencer"
    Host     string   `toml:"host"`      // SSH host (from ~/.ssh/config or user@host)
    Role     string   `toml:"role"`      // "sequencer", "batcher", "experimenter"
    Tunnels  []string `toml:"tunnels"`   // Expected tunnels (for status checking)
    Services []string `toml:"services"`  // tmux session names to monitor
}

// Server represents a connected remote server
type Server struct {
    Config     ServerConfig
    Client     *ssh.Client
    Status     ServerStatus
    Tunnels    []TunnelStatus
    Services   []ServiceStatus
    LogBuffer  *ring.Buffer
}

type ServerStatus int
const (
    StatusDisconnected ServerStatus = iota
    StatusConnecting
    StatusConnected
    StatusError
)

type TunnelStatus struct {
    Name      string
    LocalPort int
    Remote    string
    Running   bool
}

type ServiceStatus struct {
    Name    string
    Running bool
    Uptime  time.Duration
    CPU     float64
    Memory  uint64
}
```

## Features

### Phase 1: Core Functionality
- [x] SSH connection management with agent forwarding
- [x] Server status overview
- [x] Tunnel status monitoring
- [x] tmux session status
- [x] Basic start/stop commands

### Phase 2: Log Aggregation
- [ ] Real-time log streaming from all servers
- [ ] Log filtering and search
- [ ] Log level highlighting
- [ ] Export logs to file

### Phase 3: Advanced Features
- [ ] Metrics dashboard (integrate with Prometheus endpoints)
- [ ] Alerts for service failures
- [ ] Configuration editing
- [ ] Deployment automation

## Configuration File

```toml
# rollup-remote.toml

[[servers]]
name = "sequencer"
host = "remote-sequencer"
role = "sequencer"
tunnels = ["4444:rskj1:4444"]
services = ["rollup-sequencer"]

[[servers]]
name = "batcher"
host = "remote-batcher"
role = "batcher"
tunnels = ["4444:rskj2:4444", "8545:sequencer:8545", "9545:sequencer:9545"]
services = ["rollup-batcher"]

[[servers]]
name = "experimenter"
host = "remote-experimenter"
role = "experimenter"
tunnels = ["8545:sequencer:8545", "9545:sequencer:9545", "7300:batcher:7300", "8548:batcher:8548"]
services = ["rollup-experimenter"]
```

## Usage

```bash
# Start the TUI (connects to all servers)
rollup-remote

# Connect with custom config
rollup-remote --config /path/to/rollup-remote.toml

# List servers and their status (non-interactive)
rollup-remote status

# Start a specific service
rollup-remote start sequencer

# Stop all services
rollup-remote stop --all

# Tail logs from all servers
rollup-remote logs --follow

# Execute command on a server
rollup-remote exec sequencer "tmux list-sessions"
```

## Implementation Notes

### SSH Agent Integration

The tool uses Go's `x/crypto/ssh` package with SSH agent forwarding:

```go
// Connect using SSH agent (supports YubiKey)
func connectWithAgent(host string) (*ssh.Client, error) {
    socket := os.Getenv("SSH_AUTH_SOCK")
    conn, err := net.Dial("unix", socket)
    if err != nil {
        return nil, fmt.Errorf("SSH agent not available: %w", err)
    }
    
    agentClient := agent.NewClient(conn)
    
    config := &ssh.ClientConfig{
        User: username,
        Auth: []ssh.AuthMethod{
            ssh.PublicKeysCallback(agentClient.Signers),
        },
        HostKeyCallback: ssh.InsecureIgnoreHostKey(), // or use known_hosts
    }
    
    return ssh.Dial("tcp", host+":22", config)
}
```

### Tunnel Status Detection

Check if tunnels are running by looking for autossh processes:

```go
func (s *Server) CheckTunnels() error {
    session, err := s.Client.NewSession()
    if err != nil {
        return err
    }
    defer session.Close()
    
    output, err := session.CombinedOutput("pgrep -af autossh")
    // Parse output to determine which tunnels are active
    ...
}
```

### tmux Session Management

```go
func (s *Server) ListSessions() ([]string, error) {
    output, err := s.RunCommand("tmux list-sessions -F '#{session_name}'")
    ...
}

func (s *Server) AttachSession(name string) error {
    // Create PTY session for interactive attach
    ...
}
```
