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

//go:build !nocpu

package collector

import (
	"testing"

	"github.com/alecthomas/kingpin/v2"
)

func TestCPUFreqPrefixFlag(t *testing.T) {
	flag := kingpin.CommandLine.GetFlag("collector.cpufreq.enable-cpufreq-prefix")
	if flag == nil {
		t.Fatal("collector.cpufreq.enable-cpufreq-prefix flag is missing")
	}

	// 只解析参数，避免修改全局开关影响同一进程内的其他测试。
	context, err := kingpin.CommandLine.ParseContext([]string{"--collector.cpufreq.enable-cpufreq-prefix"})
	if err != nil {
		t.Fatal(err)
	}
	if len(context.Elements) != 1 || context.Elements[0].Clause != flag {
		t.Fatalf("unexpected parsed elements for cpufreq prefix flag: %+v", context.Elements)
	}
}
