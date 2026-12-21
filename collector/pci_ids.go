// Copyright 2024 The Prometheus Authors
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package collector

import (
	"bufio"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
)

type pciIDProvider struct {
	pciVendors    map[string]string
	pciDevices    map[string]map[string]string
	pciSubsystems map[string]map[string]string
	pciClasses    map[string]string
	pciSubclasses map[string]string
	pciProgIfs    map[string]string
	logger        *slog.Logger
}

func newPCIIDProvider(logger *slog.Logger, paths []string, customPath string) *pciIDProvider {
	p := &pciIDProvider{logger: logger}
	p.reset()
	p.load(paths, customPath)
	return p
}

func (p *pciIDProvider) reset() {
	p.pciVendors = make(map[string]string)
	p.pciDevices = make(map[string]map[string]string)
	p.pciSubsystems = make(map[string]map[string]string)
	p.pciClasses = make(map[string]string)
	p.pciSubclasses = make(map[string]string)
	p.pciProgIfs = make(map[string]string)
}

func sanitizePCIName(name string) string {
	return strings.TrimSpace(strings.ToValidUTF8(name, ""))
}

func isHexID(s string, length int) bool {
	if len(s) != length {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func (p *pciIDProvider) load(paths []string, customPath string) {
	var file *os.File
	var err error

	// Use custom pci.ids file if specified
	if customPath != "" {
		file, err = os.Open(customPath)
		if err != nil {
			p.debug("Failed to open PCI IDs file", "file", customPath, "error", err)
			p.warn("Failed to load PCI IDs file",
				"flag", "--collector.pcidevice.idsfile",
				"configured_file", customPath,
				"loaded", false,
				"error", err,
			)
			return
		}
		p.debug("Loading PCI IDs from", "file", customPath)
	} else {
		// Try each possible default path
		for _, path := range paths {
			fullPath := rootfsFilePath(path)
			file, err = os.Open(fullPath)
			if err == nil {
				p.debug("Loading PCI IDs from default path", "path", fullPath)
				break
			}
		}
		if err != nil {
			p.debug("Failed to open any default PCI IDs file", "error", err)
			return
		}
	}
	defer file.Close()

	if err := p.parse(file); err != nil {
		p.debug("Failed to scan PCI IDs file", "error", err)
		if customPath != "" {
			p.warn("Failed to load PCI IDs file",
				"flag", "--collector.pcidevice.idsfile",
				"configured_file", customPath,
				"loaded", false,
				"error", err,
			)
		}
		return
	}

	// Debug summary
	totalDevices := 0
	for _, devices := range p.pciDevices {
		totalDevices += len(devices)
	}
	totalSubsystems := 0
	for _, subsystems := range p.pciSubsystems {
		totalSubsystems += len(subsystems)
	}

	p.debug("Loaded PCI device data",
		"vendors", len(p.pciVendors),
		"devices", totalDevices,
		"subsystems", totalSubsystems,
		"classes", len(p.pciClasses),
		"subclasses", len(p.pciSubclasses),
		"progIfs", len(p.pciProgIfs),
	)

	if customPath != "" {
		p.info("Loaded PCI IDs file",
			"flag", "--collector.pcidevice.idsfile",
			"configured_file", customPath,
			"loaded", true,
			"vendors", len(p.pciVendors),
			"devices", totalDevices,
			"subsystems", totalSubsystems,
			"classes", len(p.pciClasses),
			"subclasses", len(p.pciSubclasses),
			"progIfs", len(p.pciProgIfs),
		)
	}
}

func (p *pciIDProvider) parse(r io.Reader) error {
	scanner := bufio.NewScanner(r)
	var currentVendor, currentDevice, currentBaseClass, currentSubclass string
	var inClassContext bool

	for scanner.Scan() {
		line := scanner.Text()
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}

		// Handle class lines (starts with 'C ')
		if after, ok := strings.CutPrefix(line, "C "); ok {
			inClassContext = true
			currentVendor = ""
			currentDevice = ""
			currentBaseClass = ""
			currentSubclass = ""
			if !strings.HasPrefix(after, " ") {
				parts := strings.SplitN(after, "  ", 2)
				if len(parts) >= 2 {
					classID := strings.ToLower(strings.TrimSpace(parts[0]))
					className := sanitizePCIName(parts[1])
					if isHexID(classID, 2) && className != "" {
						p.pciClasses[classID] = className
						currentBaseClass = classID
					}
				}
			}
			continue
		}

		// Handle subclass lines (single tab after class)
		if after, ok := strings.CutPrefix(line, "\t"); ok && !strings.HasPrefix(after, "\t") && inClassContext {
			currentSubclass = ""
			if currentBaseClass != "" && !strings.HasPrefix(after, " ") {
				parts := strings.SplitN(after, "  ", 2)
				if len(parts) >= 2 {
					subclassID := strings.ToLower(strings.TrimSpace(parts[0]))
					subclassName := sanitizePCIName(parts[1])
					if isHexID(subclassID, 2) && subclassName != "" {
						// Store as base class + subclass
						fullClassID := currentBaseClass + subclassID
						p.pciSubclasses[fullClassID] = subclassName
						currentSubclass = fullClassID
					}
				}
			}
			continue
		}

		// Handle programming interface lines (double tab after subclass)
		if after, ok := strings.CutPrefix(line, "\t\t"); ok && !strings.HasPrefix(after, "\t") && inClassContext {
			if currentSubclass != "" && !strings.HasPrefix(after, " ") {
				parts := strings.SplitN(after, "  ", 2)
				if len(parts) >= 2 {
					progIfID := strings.ToLower(strings.TrimSpace(parts[0]))
					progIfName := sanitizePCIName(parts[1])
					if isHexID(progIfID, 2) && progIfName != "" {
						// Store as base class + subclass + programming interface
						fullClassID := currentSubclass + progIfID
						p.pciProgIfs[fullClassID] = progIfName
					}
				}
			}
			continue
		}

		// Handle vendor lines (and reset context on any non-tab malformed top-level line)
		if !strings.HasPrefix(line, "\t") {
			currentVendor = ""
			currentDevice = ""
			currentBaseClass = ""
			currentSubclass = ""
			inClassContext = false
			if !strings.HasPrefix(line, " ") {
				parts := strings.SplitN(line, "  ", 2)
				if len(parts) >= 2 {
					vendorID := strings.ToLower(strings.TrimSpace(parts[0]))
					vendorName := sanitizePCIName(parts[1])
					if isHexID(vendorID, 4) && vendorName != "" {
						currentVendor = vendorID
						p.pciVendors[currentVendor] = vendorName
					}
				}
			}
			continue
		}

		// Handle device lines (single tab)
		if after, ok := strings.CutPrefix(line, "\t"); ok && !strings.HasPrefix(after, "\t") {
			currentDevice = ""
			if currentVendor != "" && !strings.HasPrefix(after, " ") {
				parts := strings.SplitN(after, "  ", 2)
				if len(parts) >= 2 {
					deviceID := strings.ToLower(strings.TrimSpace(parts[0]))
					deviceName := sanitizePCIName(parts[1])
					if isHexID(deviceID, 4) && deviceName != "" {
						currentDevice = deviceID
						if p.pciDevices[currentVendor] == nil {
							p.pciDevices[currentVendor] = make(map[string]string)
						}
						p.pciDevices[currentVendor][currentDevice] = deviceName
					}
				}
			}
			continue
		}

		// Handle subsystem lines (double tab)
		if after, ok := strings.CutPrefix(line, "\t\t"); ok && !strings.HasPrefix(after, "\t") {
			if currentVendor != "" && currentDevice != "" && !strings.HasPrefix(after, " ") {
				parts := strings.SplitN(after, "  ", 2)
				if len(parts) >= 2 {
					subsysID := strings.ToLower(strings.TrimSpace(parts[0]))
					subsysName := sanitizePCIName(parts[1])
					// Convert subsystem ID from "vendor device" format to "vendor:device" format
					subsysParts := strings.Fields(subsysID)
					if subsysName != "" && len(subsysParts) == 2 && isHexID(subsysParts[0], 4) && isHexID(subsysParts[1], 4) {
						key := fmt.Sprintf("%s:%s", currentVendor, currentDevice)
						if p.pciSubsystems[key] == nil {
							p.pciSubsystems[key] = make(map[string]string)
						}
						subsysKey := fmt.Sprintf("%s:%s", subsysParts[0], subsysParts[1])
						p.pciSubsystems[key][subsysKey] = subsysName
					}
				}
			}
		}
	}

	if err := scanner.Err(); err != nil {
		p.reset()
		return err
	}

	return nil
}

func (p *pciIDProvider) debug(msg string, args ...any) {
	if p.logger != nil {
		p.logger.Debug(msg, args...)
	}
}

func (p *pciIDProvider) info(msg string, args ...any) {
	if p.logger != nil {
		p.logger.Info(msg, args...)
	}
}

func (p *pciIDProvider) warn(msg string, args ...any) {
	if p.logger != nil {
		p.logger.Warn(msg, args...)
	}
}

func (p *pciIDProvider) lookupVendorName(vendorID string) (string, bool) {
	vendorID = normalizePCIID(vendorID)
	name, ok := p.pciVendors[vendorID]
	return name, ok && name != ""
}

func (p *pciIDProvider) getVendorName(vendorID string) string {
	if name, ok := p.lookupVendorName(vendorID); ok {
		return name
	}
	return normalizePCIID(vendorID)
}

func (p *pciIDProvider) lookupDeviceName(vendorID, deviceID string) (string, bool) {
	vendorID = normalizePCIID(vendorID)
	deviceID = normalizePCIID(deviceID)

	if devices, ok := p.pciDevices[vendorID]; ok {
		name, ok := devices[deviceID]
		return name, ok && name != ""
	}
	return "", false
}

func (p *pciIDProvider) getDeviceName(vendorID, deviceID string) string {
	if name, ok := p.lookupDeviceName(vendorID, deviceID); ok {
		return name
	}
	return normalizePCIID(deviceID)
}

func (p *pciIDProvider) lookupSubsystemName(vendorID, deviceID, subsysVendorID, subsysDeviceID string) (string, bool) {
	vendorID = normalizePCIID(vendorID)
	deviceID = normalizePCIID(deviceID)
	subsysVendorID = normalizePCIID(subsysVendorID)
	subsysDeviceID = normalizePCIID(subsysDeviceID)

	key := fmt.Sprintf("%s:%s", vendorID, deviceID)
	subsysKey := fmt.Sprintf("%s:%s", subsysVendorID, subsysDeviceID)

	if subsystems, ok := p.pciSubsystems[key]; ok {
		name, ok := subsystems[subsysKey]
		return name, ok && name != ""
	}
	return "", false
}
