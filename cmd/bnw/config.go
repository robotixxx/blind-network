package main

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
)

type bnwConfig map[string][]string

var configKeys = map[string]bool{
	"directorylisten":    true,
	"directorykey":       true,
	"directoryurl":       true,
	"directorypublickey": true,
	"directorystate":     true,
	"circuithops":        true,
	"socksport":          true,
	"relaynickname":      true,
	"relaylisten":        true,
	"relayadvertise":     true,
	"relayidentity":      true,
	"serviceidentity":    true,
	"servicetarget":      true,
	"serviceport":        true,
	"introductionpoints": true,
	"usetor":             true,
	"torsocksport":       true,
	"disableexit":        true,
}

func findConfigPath(args []string) (string, error) {
	path := ""
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if strings.HasPrefix(arg, "-config=") {
			path = strings.TrimPrefix(arg, "-config=")
		} else if arg == "-config" || arg == "--config" {
			if i+1 >= len(args) {
				return "", errors.New("-config requires a file path")
			}
			i++
			path = args[i]
		}
	}
	return path, nil
}

func loadConfig(args []string) (string, bnwConfig, error) {
	path, err := findConfigPath(args)
	if err != nil {
		return "", nil, err
	}
	cfg := make(bnwConfig)
	if path == "" {
		return "", cfg, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return "", nil, fmt.Errorf("open config %s: %w", path, err)
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if hash := strings.IndexByte(line, '#'); hash >= 0 {
			line = strings.TrimSpace(line[:hash])
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return "", nil, fmt.Errorf("config %s:%d: expected directive and value", path, lineNo)
		}
		key := strings.ToLower(fields[0])
		if !configKeys[key] {
			return "", nil, fmt.Errorf("config %s:%d: unknown directive %q", path, lineNo, fields[0])
		}
		value := strings.TrimSpace(strings.TrimPrefix(line, fields[0]))
		value = strings.Trim(value, "\"'")
		if value == "" {
			return "", nil, fmt.Errorf("config %s:%d: directive %s needs a value", path, lineNo, fields[0])
		}
		if key == "serviceport" {
			cfg[key] = append(cfg[key], value)
		} else {
			cfg[key] = []string{value}
		}
	}
	if err := scanner.Err(); err != nil {
		return "", nil, err
	}
	return path, cfg, nil
}

func (c bnwConfig) get(key, fallback string) string {
	if values := c[strings.ToLower(key)]; len(values) != 0 {
		return values[len(values)-1]
	}
	return fallback
}

func (c bnwConfig) getInt(key string, fallback int) (int, error) {
	values := c[strings.ToLower(key)]
	if len(values) == 0 {
		return fallback, nil
	}
	n, err := strconv.Atoi(values[len(values)-1])
	if err != nil {
		return 0, fmt.Errorf("config directive %s: %w", key, err)
	}
	return n, nil
}

func (c bnwConfig) servicePorts() (map[uint16]string, error) {
	ports := make(map[uint16]string)
	for _, value := range c["serviceport"] {
		fields := strings.Fields(value)
		if len(fields) != 2 {
			return nil, fmt.Errorf("config directive ServicePort expects: <virtual-port> <local-host:port>")
		}
		port, err := strconv.ParseUint(fields[0], 10, 16)
		if err != nil || port == 0 {
			return nil, fmt.Errorf("config directive ServicePort has invalid virtual port %q", fields[0])
		}
		if _, _, err := net.SplitHostPort(fields[1]); err != nil {
			return nil, fmt.Errorf("config directive ServicePort has invalid local target %q", fields[1])
		}
		ports[uint16(port)] = fields[1]
	}
	return ports, nil
}

func (c bnwConfig) torProxy() (string, error) {
	value := strings.ToLower(strings.TrimSpace(c.get("UseTor", "off")))
	switch value {
	case "", "0", "false", "no", "off":
		return "", nil
	case "1", "true", "yes", "on":
		return listenAddress(c.get("TorSocksPort", "127.0.0.1:9150"), "127.0.0.1:9150"), nil
	default:
		return "", fmt.Errorf("config directive UseTor expects on/off, yes/no, true/false, or 1/0")
	}
}

func (c bnwConfig) getBool(key string, fallback bool) (bool, error) {
	value := strings.ToLower(strings.TrimSpace(c.get(key, "")))
	if value == "" {
		return fallback, nil
	}
	switch value {
	case "1", "true", "yes", "on":
		return true, nil
	case "0", "false", "no", "off":
		return false, nil
	default:
		return false, fmt.Errorf("config directive %s expects on/off, yes/no, true/false, or 1/0", key)
	}
}

func listenAddress(value, defaultAddress string) string {
	if value == "" {
		return defaultAddress
	}
	if _, _, err := net.SplitHostPort(value); err == nil {
		return value
	}
	if _, err := strconv.Atoi(value); err == nil {
		return net.JoinHostPort("127.0.0.1", value)
	}
	return value
}
