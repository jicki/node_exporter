// Copyright The Prometheus Authors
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
	"bytes"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/prometheus/client_golang/prometheus"
)

func TestGPUInfoResolverPrefersPCIIDsNames(t *testing.T) {
	resolver := gpuInfoResolver{
		pciProvider: newTestPCIIDProvider(t, `10de  NVIDIA Corporation
	1eb8  PCI IDs Tesla T4
1002  Advanced Micro Devices, Inc. [AMD/ATI]
	744c  Radeon RX 7900 XTX
8086  Intel Corporation
	56a0  Arc A770 Graphics
`),
	}

	tests := []struct {
		name     string
		vendorID string
		deviceID string
		want     string
	}{
		{
			name:     "nvidia pci ids name overrides hardcoded fallback",
			vendorID: "0x10de",
			deviceID: "0x1eb8",
			want:     "PCI IDs Tesla T4",
		},
		{
			name:     "amd product name comes from pci ids",
			vendorID: "0x1002",
			deviceID: "0x744c",
			want:     "Radeon RX 7900 XTX",
		},
		{
			name:     "intel product name comes from pci ids",
			vendorID: "0x8086",
			deviceID: "0x56a0",
			want:     "Arc A770 Graphics",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := resolver.productName(tt.vendorID, tt.deviceID); got != tt.want {
				t.Fatalf("productName(%q, %q) = %q, want %q", tt.vendorID, tt.deviceID, got, tt.want)
			}
		})
	}

	if got := resolver.vendorName("0x1002"); got != "Advanced Micro Devices, Inc. [AMD/ATI]" {
		t.Fatalf("vendorName() = %q, want %q", got, "Advanced Micro Devices, Inc. [AMD/ATI]")
	}
}

func TestGPUInfoResolverFallsBackWhenPCIIDsMissing(t *testing.T) {
	resolver := gpuInfoResolver{
		pciProvider: newTestPCIIDProvider(t, ""),
	}

	if got := resolver.productName("0x10de", "0x1eb8"); got != "NVIDIA Tesla T4" {
		t.Fatalf("productName() = %q, want %q", got, "NVIDIA Tesla T4")
	}

	if got := resolver.productName("0x10de", "0x2685"); got != "NVIDIA GeForce RTX 4090 D" {
		t.Fatalf("productName() = %q, want %q", got, "NVIDIA GeForce RTX 4090 D")
	}

	if got := resolver.productName("0X10DE", "0X1EB8"); got != "NVIDIA Tesla T4" {
		t.Fatalf("productName(uppercase) = %q, want %q", got, "NVIDIA Tesla T4")
	}

	if got := resolver.productName("0x1002", "0xffff"); got != "0xffff" {
		t.Fatalf("productName() = %q, want %q", got, "0xffff")
	}

	if got := resolver.vendorName("0x1002"); got != "AMD/ATI" {
		t.Fatalf("vendorName() = %q, want %q", got, "AMD/ATI")
	}

	if got := resolver.vendorName("0X1002"); got != "AMD/ATI" {
		t.Fatalf("vendorName(uppercase) = %q, want %q", got, "AMD/ATI")
	}
}

func TestPCIIDProviderAllowsNilLogger(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pci.ids")
	if err := os.WriteFile(path, []byte("10de  NVIDIA Corporation\n"), 0o644); err != nil {
		t.Fatalf("failed to write test pci.ids: %v", err)
	}

	provider := newPCIIDProvider(nil, nil, path)
	if got := provider.getVendorName("0x10de"); got != "NVIDIA Corporation" {
		t.Fatalf("getVendorName() = %q, want %q", got, "NVIDIA Corporation")
	}
}

func TestPCIIDProviderLogsCustomFileLoadSuccess(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pci.ids")
	if err := os.WriteFile(path, []byte("10de  NVIDIA Corporation\n\t1eb8  NVIDIA Tesla T4\n"), 0o644); err != nil {
		t.Fatalf("failed to write test pci.ids: %v", err)
	}

	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelInfo}))
	provider := newPCIIDProvider(logger, nil, path)
	if got := provider.getDeviceName(vendorNVIDIA, "0x1eb8"); got != "NVIDIA Tesla T4" {
		t.Fatalf("getDeviceName() = %q, want %q", got, "NVIDIA Tesla T4")
	}

	for _, want := range []string{
		`"level":"INFO"`,
		`"msg":"Loaded PCI IDs file"`,
		`"flag":"--collector.pcidevice.idsfile"`,
		`"configured_file":"` + path + `"`,
		`"loaded":true`,
	} {
		if !strings.Contains(logs.String(), want) {
			t.Fatalf("expected log to contain %s, got %s", want, logs.String())
		}
	}
}

func TestPCIIDProviderLogsCustomFileLoadFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.ids")

	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelInfo}))
	provider := newPCIIDProvider(logger, nil, path)
	if got := provider.getVendorName(vendorNVIDIA); got != "10de" {
		t.Fatalf("getVendorName() = %q, want %q", got, "10de")
	}

	for _, want := range []string{
		`"level":"WARN"`,
		`"msg":"Failed to load PCI IDs file"`,
		`"flag":"--collector.pcidevice.idsfile"`,
		`"configured_file":"` + path + `"`,
		`"loaded":false`,
	} {
		if !strings.Contains(logs.String(), want) {
			t.Fatalf("expected log to contain %s, got %s", want, logs.String())
		}
	}
}

func TestPCIIDProviderIgnoresIndentedCommentsAndBlankLines(t *testing.T) {
	provider := newParsedPCIIDProvider(t, strings.Join([]string{
		"10de  NVIDIA Corporation",
		"\t# Section  With Spaces",
		"\t1eb8  NVIDIA Tesla T4",
		"    ",
		"\t  ",
		"    # GeForce RTX 40 Series (Ada Lovelace)",
		"\t2684  NVIDIA GeForce RTX 4090",
		"\t2685  NVIDIA GeForce RTX 4090 D",
	}, "\n")+"\n")

	if got := len(provider.pciVendors); got != 1 {
		t.Fatalf("len(pciVendors) = %d, want 1 (%v)", got, provider.pciVendors)
	}
	if _, exists := provider.pciVendors[""]; exists {
		t.Fatalf("unexpected empty vendor key in pciVendors: %v", provider.pciVendors)
	}

	devices := provider.pciDevices[normalizePCIID(vendorNVIDIA)]
	if got := len(devices); got != 3 {
		t.Fatalf("len(pciDevices[10de]) = %d, want 3 (%v)", got, devices)
	}

	tests := map[string]string{
		"0x1eb8": "NVIDIA Tesla T4",
		"0x2684": "NVIDIA GeForce RTX 4090",
		"0x2685": "NVIDIA GeForce RTX 4090 D",
	}
	for deviceID, want := range tests {
		if got := provider.getDeviceName(vendorNVIDIA, deviceID); got != want {
			t.Fatalf("getDeviceName(%q) = %q, want %q", deviceID, got, want)
		}
	}
}

func TestPCIIDProviderSanitizesInvalidUTF8(t *testing.T) {
	provider := newParsedPCIIDProvider(t, strings.Join([]string{
		"10de  NVIDIA \xff Corporation",
		"\t2685  NVIDIA \xfe GeForce RTX 4090 D",
		"C 03  Display \xff controller",
		"\t00  VGA \xfe controller",
		"\t\t00  VGA \xfd interface",
	}, "\n")+"\n")

	vendor := provider.getVendorName(vendorNVIDIA)
	if !utf8.ValidString(vendor) || vendor != "NVIDIA  Corporation" {
		t.Fatalf("getVendorName() = %q, want valid UTF-8 %q", vendor, "NVIDIA  Corporation")
	}

	model := provider.getDeviceName(vendorNVIDIA, "0x2685")
	if !utf8.ValidString(model) || model != "NVIDIA  GeForce RTX 4090 D" {
		t.Fatalf("getDeviceName() = %q, want valid UTF-8 %q", model, "NVIDIA  GeForce RTX 4090 D")
	}

	desc := prometheus.NewDesc("node_gpu_info", "GPU info", []string{"vendor", "model"}, nil)
	if _, err := prometheus.NewConstMetric(desc, prometheus.GaugeValue, 1, vendor, model); err != nil {
		t.Fatalf("NewConstMetric failed for sanitized labels: %v", err)
	}

	if got := provider.pciClasses["03"]; !utf8.ValidString(got) || got != "Display  controller" {
		t.Fatalf("pciClasses[03] = %q, want %q", got, "Display  controller")
	}
	if got := provider.pciSubclasses["0300"]; !utf8.ValidString(got) || got != "VGA  controller" {
		t.Fatalf("pciSubclasses[0300] = %q, want %q", got, "VGA  controller")
	}
	if got := provider.pciProgIfs["030000"]; !utf8.ValidString(got) || got != "VGA  interface" {
		t.Fatalf("pciProgIfs[030000] = %q, want %q", got, "VGA  interface")
	}
}

func TestPCIIDProviderCaseInsensitiveAndRejectsEmptyNames(t *testing.T) {
	provider := newParsedPCIIDProvider(t, strings.Join([]string{
		"10DE  NVIDIA Custom",
		"\t1EB8  Custom T4",
		"\t2685    ",
		"1002    ",
	}, "\n")+"\n")

	resolver := gpuInfoResolver{pciProvider: provider}

	if got := resolver.vendorName("0X10DE"); got != "NVIDIA Custom" {
		t.Fatalf("vendorName(0X10DE) = %q, want %q", got, "NVIDIA Custom")
	}
	if got := resolver.productName("0X10DE", "0X1EB8"); got != "Custom T4" {
		t.Fatalf("productName(0X10DE, 0X1EB8) = %q, want %q", got, "Custom T4")
	}
	// 空设备名称不得覆盖内置回退表。
	if got := resolver.productName(vendorNVIDIA, "0x2685"); got != "NVIDIA GeForce RTX 4090 D" {
		t.Fatalf("productName(0x10de, 0x2685) = %q, want %q", got, "NVIDIA GeForce RTX 4090 D")
	}
	// 空厂商名称不得覆盖默认厂商回退。
	if got := resolver.vendorName(vendorAMD); got != "AMD/ATI" {
		t.Fatalf("vendorName(0x1002) = %q, want %q", got, "AMD/ATI")
	}
}

func TestPCIIDProviderResetsContextOnMalformedParentsAndParsesHierarchy(t *testing.T) {
	provider := newParsedPCIIDProvider(t, strings.Join([]string{
		"C 06  Bridge device",
		"\t04  PCI bridge",
		"\t\t00  Normal decode",
		"C 01 BadClassSingleSpace",
		"\t08  Should Not Attach To 06",
		"C gg  NonHexClass",
		"\t09  Should Not Attach Either",
		"C 02  Network controller",
		"\t00 BadSubclassSingleSpace",
		"\t\t01  Should Not Attach To Prev Subclass",
		"\t01  Token ring",
		"\t\t02  Valid ProgIf",
		"10de  NVIDIA Corporation",
		"\t2685  NVIDIA GeForce RTX 4090 D",
		"\t\t10DE 1234  Valid Subsystem",
		"\t\t10de\t1235  TabInSubsys",
		"\t2684 BadDeviceSingleSpace",
		"\t\t10de 5678  Should Not Attach To 2685",
		"\tgggg  NonHexDevice",
		"\t\t10de 9abc  Should Not Attach To NonHexDevice",
		"1002 AMD",
		"\t744c  Should Not Attach To 10de",
		"10de  NVIDIA Corporation",
		" 1002  Leading Space Malformed Vendor",
		"\t744d  Should Not Attach After Space-Indented Vendor",
		"10de  NVIDIA Corporation",
		"zzzz  NonHexVendor",
		"\t744e  Should Not Attach After NonHexVendor",
		"10d  ShortVendor",
		"\t744f  Should Not Attach After ShortVendor",
		"10de  NVIDIA Corporation",
		"1002\t  TabInVendor",
		"\t7450  Should Not Attach After TabInVendor",
	}, "\n")+"\n")

	if got := provider.pciClasses["06"]; got != "Bridge device" {
		t.Fatalf("pciClasses[06] = %q, want %q", got, "Bridge device")
	}
	if _, exists := provider.pciClasses["gg"]; exists {
		t.Fatalf("non-hex class should not be loaded: %v", provider.pciClasses)
	}
	if _, exists := provider.pciSubclasses["0608"]; exists {
		t.Fatalf("malformed class leaked subclass into previous class: %v", provider.pciSubclasses)
	}
	if _, exists := provider.pciSubclasses["0609"]; exists {
		t.Fatalf("non-hex class leaked subclass into previous class: %v", provider.pciSubclasses)
	}
	if _, exists := provider.pciProgIfs["060401"]; exists {
		t.Fatalf("malformed subclass leaked progIf into previous subclass: %v", provider.pciProgIfs)
	}
	if got := provider.pciProgIfs["020102"]; got != "Valid ProgIf" {
		t.Fatalf("pciProgIfs[020102] = %q, want %q", got, "Valid ProgIf")
	}
	if got := provider.pciSubsystems["10de:2685"]["10de:1234"]; got != "Valid Subsystem" {
		t.Fatalf("pciSubsystems[10de:2685][10de:1234] = %q, want %q", got, "Valid Subsystem")
	}
	for _, leaked := range []string{"10de:1235", "10de:5678", "10de:9abc"} {
		if _, exists := provider.pciSubsystems["10de:2685"][leaked]; exists {
			t.Fatalf("malformed subsystem/device leaked subsystem %q into previous device: %v", leaked, provider.pciSubsystems)
		}
	}
	if _, exists := provider.pciVendors["1002"]; exists {
		t.Fatalf("tab-tainted vendor should not be loaded: %v", provider.pciVendors)
	}
	if _, exists := provider.pciVendors["zzzz"]; exists {
		t.Fatalf("non-hex vendor should not be loaded: %v", provider.pciVendors)
	}
	if _, exists := provider.pciVendors["10d"]; exists {
		t.Fatalf("short vendor should not be loaded: %v", provider.pciVendors)
	}
	for _, leakedDev := range []string{"0x744c", "0x744d", "0x744e", "0x744f", "0x7450", "0xgggg"} {
		if got := provider.getDeviceName(vendorNVIDIA, leakedDev); got != normalizePCIID(leakedDev) {
			t.Fatalf("malformed parent leaked device %q into 10de: got %q", leakedDev, got)
		}
	}
}

func TestPCIIDProviderHandlesScannerErrors(t *testing.T) {
	p := &pciIDProvider{}
	p.reset()
	oversized := "10de  NVIDIA Corporation\n\t2685  " + strings.Repeat("a", bufio.MaxScanTokenSize+1) + "\n"
	if err := p.parse(strings.NewReader(oversized)); err == nil {
		t.Fatal("parse() returned nil error for oversized line, want error")
	}
	if len(p.pciVendors) != 0 || len(p.pciDevices) != 0 {
		t.Fatalf("expected maps to be reset on scanner error, got vendors=%v devices=%v", p.pciVendors, p.pciDevices)
	}

	// 将目录作为自定义文件传入，用于触发文件打开后扫描阶段读取失败。
	dirPath := t.TempDir()
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelInfo}))
	provider := newPCIIDProvider(logger, nil, dirPath)
	if len(provider.pciVendors) != 0 {
		t.Fatalf("expected empty vendors on directory scan failure, got %v", provider.pciVendors)
	}
	logOutput := logs.String()
	for _, want := range []string{
		`"level":"WARN"`,
		`"msg":"Failed to load PCI IDs file"`,
		`"loaded":false`,
	} {
		if !strings.Contains(logOutput, want) {
			t.Fatalf("expected log to contain %s, got %s", want, logOutput)
		}
	}
	if strings.Contains(logOutput, `"loaded":true`) {
		t.Fatalf("did not expect loaded:true log on scanner failure, got %s", logOutput)
	}
}

func newParsedPCIIDProvider(t *testing.T, content string) *pciIDProvider {
	t.Helper()

	p := &pciIDProvider{logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	p.reset()
	if err := p.parse(strings.NewReader(content)); err != nil {
		t.Fatalf("parse() failed: %v", err)
	}
	return p
}

func TestNVIDIAFallbackKnownMappings(t *testing.T) {
	resolver := gpuInfoResolver{}

	wantMappings := map[string]string{
		// Corrected non-A100/H100 mappings
		"0x1db1": "NVIDIA Tesla V100-SXM2-16GB",
		"0x1db5": "NVIDIA Tesla V100-SXM2-32GB",
		"0x1db6": "NVIDIA Tesla V100-PCIE-32GB",
		"0x1db7": "NVIDIA Tesla V100-DGXS-32GB",
		"0x1e30": "NVIDIA Quadro RTX 6000/8000",
		"0x1e37": "NVIDIA Tesla T10 16GB",
		"0x20f5": "NVIDIA A800 80GB PCIe",
		"0x2322": "NVIDIA H800 PCIe",
		"0x2324": "NVIDIA H800",
		"0x233a": "NVIDIA H800 NVL",
		"0x233d": "NVIDIA H100 96GB",
		"0x27b0": "NVIDIA RTX 4000 SFF Ada Generation",
		"0x27b8": "NVIDIA L4",
		"0x2c18": "NVIDIA GeForce RTX 5090 Laptop GPU",
		"0x2c19": "NVIDIA GeForce RTX 5080 Laptop GPU",
		"0x2786": "NVIDIA GeForce RTX 4070",
		"0x28a0": "NVIDIA GeForce RTX 4060 Laptop GPU",
		"0x28a1": "NVIDIA GeForce RTX 4050 Laptop GPU",
		"0x2203": "NVIDIA GeForce RTX 3090 Ti",
		"0x2205": "NVIDIA GeForce RTX 3080 Ti 20GB",
		"0x2207": "NVIDIA GeForce RTX 3070 Ti",
		"0x2420": "NVIDIA GeForce RTX 3080 Ti Laptop GPU",
		"0x1e81": "NVIDIA GeForce RTX 2080 SUPER",
		"0x1e84": "NVIDIA GeForce RTX 2070 SUPER",
		"0x1f42": "NVIDIA GeForce RTX 2060 SUPER",
		"0x2230": "NVIDIA RTX A6000",
		"0x2231": "NVIDIA RTX A5000",
		"0x2232": "NVIDIA RTX A4500",
		"0x2235": "NVIDIA A40",
		"0x25a2": "NVIDIA GeForce RTX 3050 Laptop GPU",
		"0x25a5": "NVIDIA GeForce RTX 3050 Laptop GPU",
		"0x25b6": "NVIDIA A16 / A2",
		"0x25b8": "NVIDIA RTX A2000 Laptop GPU",
		// Preserved A100 and H100 mappings
		"0x20b0": "NVIDIA A100-SXM4-40GB",
		"0x20b2": "NVIDIA A100-SXM4-40GB",
		"0x20b5": "NVIDIA A100-SXM4-80GB",
		"0x20f1": "NVIDIA A100-SXM4-80GB",
		"0x2330": "NVIDIA H100-PCIE",
		"0x2331": "NVIDIA H100-SXM5-80GB",
		"0x2339": "NVIDIA H100-NVL",
	}

	for deviceID, want := range wantMappings {
		if got := resolver.productName(vendorNVIDIA, deviceID); got != want {
			t.Errorf("productName(NVIDIA, %q) = %q, want %q", deviceID, got, want)
		}
	}

	for _, removedID := range []string{"0x2980", "0x29c0", "0x2c2c"} {
		if _, exists := nvidiaProducts[removedID]; exists {
			t.Errorf("reserved/ES device ID %q should not be in nvidiaProducts", removedID)
		}
		if got := resolver.productName(vendorNVIDIA, removedID); got != removedID {
			t.Errorf("productName(NVIDIA, %q) = %q, want raw ID %q", removedID, got, removedID)
		}
	}
}

func TestGPUInfoResolverDisambiguatesSharedDeviceBySubsystem(t *testing.T) {
	fallbackResolver := gpuInfoResolver{}
	fallbackTests := []struct {
		name           string
		vendorID       string
		deviceID       string
		subsysVendorID string
		subsysDeviceID string
		want           string
	}{
		{"A16 via subsystem", "0x10de", "0x25b6", "0x10de", "0x14a9", "NVIDIA A16"},
		{"A2 via subsystem uppercase", "0X10DE", "0X25B6", "0X10DE", "0X157E", "NVIDIA A2"},
		{"A16/A2 without subsystem", "0x10de", "0x25b6", "", "", "NVIDIA A16 / A2"},
		{"RTX 3050 Ti Laptop via subsystem", "0x10de", "0x25a2", "0x1028", "0x0baf", "NVIDIA GeForce RTX 3050 Ti Laptop GPU"},
		{"RTX 3060 Laptop via subsystem", "0x10de", "0x25a2", "0x1d05", "0x1195", "NVIDIA GeForce RTX 3060 Laptop GPU"},
		{"RTX 3050 Laptop fallback", "0x10de", "0x25a2", "0x1028", "0x9999", "NVIDIA GeForce RTX 3050 Laptop GPU"},
		{"DGX Display via subsystem", "0x10de", "0x1fb0", "0x10de", "0x1485", "NVIDIA DGX Display"},
		{"T1000 via subsystem", "0x10de", "0x1fb0", "0x10de", "0x12db", "NVIDIA T1000"},
		{"Quadro T1000 Mobile fallback", "0x10de", "0x1fb0", "", "", "NVIDIA Quadro T1000 Mobile"},
		{"Quadro RTX 8000 on 1e30", "0x10de", "0x1e30", "0x10de", "0x129e", "NVIDIA Quadro RTX 8000"},
		{"Quadro RTX 8000 on 1e78", "0x10de", "0x1e78", "0x10de", "0x13d8", "NVIDIA Quadro RTX 8000"},
		{"Quadro RTX 6000 on 1e78", "0x10de", "0x1e78", "0x10de", "0x13d9", "NVIDIA Quadro RTX 6000"},
	}
	for _, tt := range fallbackTests {
		t.Run(tt.name, func(t *testing.T) {
			if got := fallbackResolver.productNameWithSubsystem(tt.vendorID, tt.deviceID, tt.subsysVendorID, tt.subsysDeviceID); got != tt.want {
				t.Fatalf("productNameWithSubsystem() = %q, want %q", got, tt.want)
			}
		})
	}

	// 验证自定义 pci.ids 的子系统只用于共享 Device ID，不会按 AIB 厂商拆分普通显卡型号。
	pciResolver := gpuInfoResolver{
		pciProvider: newParsedPCIIDProvider(t, strings.Join([]string{
			"10de  NVIDIA Corporation",
			"\t25b6  Custom A16/A2",
			"\t\t10de 157e  Custom A2",
			"\t2684  NVIDIA GeForce RTX 4090",
			"\t\t1043 889c  ASUS ROG Strix RTX 4090",
		}, "\n")+"\n"),
	}
	if got := pciResolver.productNameWithSubsystem("0x10de", "0x25b6", "0x10de", "0x157e"); got != "Custom A2" {
		t.Fatalf("shared device with pci.ids subsystem = %q, want %q", got, "Custom A2")
	}
	if got := pciResolver.productNameWithSubsystem("0x10de", "0x2684", "0x1043", "0x889c"); got != "NVIDIA GeForce RTX 4090" {
		t.Fatalf("non-shared device should ignore AIB subsystem name: got %q, want %q", got, "NVIDIA GeForce RTX 4090")
	}

	// 验证外部 pci.ids 仅含通用设备名（无子系统条目）时，共享 Device ID 仍能通过内置子系统表精确区分。
	genericPCIResolver := gpuInfoResolver{
		pciProvider: newParsedPCIIDProvider(t, strings.Join([]string{
			"10de  NVIDIA Corporation",
			"\t25b6  GA107GL [A2 / A16]",
		}, "\n")+"\n"),
	}
	if got := genericPCIResolver.productNameWithSubsystem("0x10de", "0x25b6", "0x10de", "0x157e"); got != "NVIDIA A2" {
		t.Fatalf("shared device hybrid fallback (A2) = %q, want %q", got, "NVIDIA A2")
	}
	if got := genericPCIResolver.productNameWithSubsystem("0x10de", "0x25b6", "0x10de", "0x14a9"); got != "NVIDIA A16" {
		t.Fatalf("shared device hybrid fallback (A16) = %q, want %q", got, "NVIDIA A16")
	}
	if got := genericPCIResolver.productNameWithSubsystem("0x10de", "0x25b6", "0x10de", "0x9999"); got != "GA107GL [A2 / A16]" {
		t.Fatalf("shared device unknown subsystem should fall back to external device name: got %q, want %q", got, "GA107GL [A2 / A16]")
	}
}

func TestExamplePCIIDsMirrorsHardcodedNVIDIAProducts(t *testing.T) {
	examplePath := filepath.Join("..", "examples", "pci.ids")
	raw, err := os.ReadFile(examplePath)
	if err != nil {
		t.Fatalf("failed to read %s: %v", examplePath, err)
	}

	seenDevices := make(map[string]int)
	seenSubsystems := make(map[string]int)
	var currentVendor, currentDevice string
	for lineNo, line := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
		if !utf8.ValidString(line) {
			t.Fatalf("examples/pci.ids:%d contains invalid UTF-8", lineNo+1)
		}
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, " ") {
			t.Fatalf("examples/pci.ids:%d has unexpected leading space: %q", lineNo+1, line)
		}
		if strings.HasPrefix(line, "#") {
			continue
		}
		if after, ok := strings.CutPrefix(line, "\t\t"); ok {
			if strings.HasPrefix(after, "\t") || strings.HasPrefix(after, " ") {
				t.Fatalf("examples/pci.ids:%d has invalid subsystem indentation: %q", lineNo+1, line)
			}
			parts := strings.SplitN(after, "  ", 2)
			if len(parts) != 2 || currentVendor == "" || currentDevice == "" {
				t.Fatalf("examples/pci.ids:%d has invalid subsystem entry: %q", lineNo+1, line)
			}
			sv, sd, ok := strings.Cut(parts[0], " ")
			if !ok || !isHexID(sv, 4) || !isHexID(sd, 4) || parts[1] == "" || parts[1] != strings.TrimSpace(parts[1]) {
				t.Fatalf("examples/pci.ids:%d has invalid subsystem ID/name: %q", lineNo+1, line)
			}
			fullKey := currentDevice + ":" + sv + ":" + sd
			if prev, dup := seenSubsystems[fullKey]; dup {
				t.Fatalf("examples/pci.ids:%d duplicates subsystem %s from line %d", lineNo+1, fullKey, prev)
			}
			seenSubsystems[fullKey] = lineNo + 1
			continue
		}
		if after, ok := strings.CutPrefix(line, "\t"); ok {
			if strings.HasPrefix(after, " ") {
				t.Fatalf("examples/pci.ids:%d has space after device tab: %q", lineNo+1, line)
			}
			parts := strings.SplitN(after, "  ", 2)
			if len(parts) != 2 || currentVendor == "" || !isHexID(parts[0], 4) || parts[1] == "" || parts[1] != strings.TrimSpace(parts[1]) {
				t.Fatalf("examples/pci.ids:%d has invalid device entry: %q", lineNo+1, line)
			}
			if prev, dup := seenDevices[parts[0]]; dup {
				t.Fatalf("examples/pci.ids:%d duplicates device ID %s from line %d", lineNo+1, parts[0], prev)
			}
			seenDevices[parts[0]] = lineNo + 1
			currentDevice = parts[0]
			continue
		}
		parts := strings.SplitN(line, "  ", 2)
		if len(parts) != 2 || !isHexID(parts[0], 4) || parts[1] == "" || parts[1] != strings.TrimSpace(parts[1]) {
			t.Fatalf("examples/pci.ids:%d has invalid vendor entry: %q", lineNo+1, line)
		}
		currentVendor = parts[0]
		currentDevice = ""
	}

	provider := newPCIIDProvider(
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		nil,
		examplePath,
	)

	if got := provider.getVendorName(vendorNVIDIA); got != "NVIDIA Corporation" {
		t.Fatalf("getVendorName() = %q, want %q", got, "NVIDIA Corporation")
	}

	devices := provider.pciDevices[normalizePCIID(vendorNVIDIA)]
	if got := len(devices); got != len(nvidiaProducts) {
		t.Fatalf("examples/pci.ids has %d NVIDIA products, want %d", got, len(nvidiaProducts))
	}

	for deviceID, want := range nvidiaProducts {
		if got := provider.getDeviceName(vendorNVIDIA, deviceID); got != want {
			t.Fatalf("getDeviceName(%q) = %q, want %q", deviceID, got, want)
		}
	}

	wantSubsysCount := 0
	for deviceID, subsysMap := range nvidiaSubsystemProducts {
		wantSubsysCount += len(subsysMap)
		for subsysKey, want := range subsysMap {
			sv, sd, _ := strings.Cut(subsysKey, ":")
			got, ok := provider.lookupSubsystemName(vendorNVIDIA, deviceID, sv, sd)
			if !ok || got != want {
				t.Fatalf("lookupSubsystemName(%q, %q) = (%q, %v), want (%q, true)", deviceID, subsysKey, got, ok, want)
			}
		}
	}
	if len(seenSubsystems) != wantSubsysCount {
		t.Fatalf("examples/pci.ids has %d subsystem entries, want %d", len(seenSubsystems), wantSubsysCount)
	}
}

func newTestPCIIDProvider(t *testing.T, content string) *pciIDProvider {
	t.Helper()

	dir := t.TempDir()
	path := filepath.Join(dir, "pci.ids")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("failed to write test pci.ids: %v", err)
	}

	return newPCIIDProvider(slog.New(slog.NewTextHandler(io.Discard, nil)), nil, path)
}
