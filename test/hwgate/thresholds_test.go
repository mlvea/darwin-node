package hwgate

import (
	"testing"
	"time"

	"github.com/mlvea/darwin-node/pkg/vzcontract"
)

func TestThresholdConstants(t *testing.T) {
	if Stage0Budget != 30*time.Second {
		t.Fatalf("stage 0 %s", Stage0Budget)
	}
	if MinNOFILE != 65536 || MaxUnixSocketPath != 96 || MinAPFSFreeBytes != 250<<30 || VMSlots != 2 {
		t.Fatalf("stage 0 limits nofile %d path %d apfs %d slots %d", MinNOFILE, MaxUnixSocketPath, MinAPFSFreeBytes, VMSlots)
	}
	if Stage1ColdBoots != 3 ||
		Stage1ClonefileP50 != 15*time.Millisecond ||
		Stage1ClonefileP95 != 50*time.Millisecond ||
		Stage1ClonefileMax != 200*time.Millisecond ||
		Stage1StartRunningP95 != 3*time.Second ||
		Stage1ColdBootP50 != 32*time.Second ||
		Stage1ColdBootP95 != 45*time.Second ||
		Stage1ColdBootHard != 75*time.Second ||
		Stage1StopP95 != 4*time.Second ||
		Stage1StopMax != 10*time.Second {
		t.Fatal("stage 1 thresholds drifted")
	}
	if Stage2Lifecycles != 20 || Stage2RaceWarnings != 0 || Stage2ObjCAborts != 0 || Stage2Drain != 5*time.Second {
		t.Fatal("stage 2 thresholds drifted")
	}
	if Stage3Pods != 6 || Stage3Concurrent != 2 || Stage3Sequential != 4 ||
		Stage3BadReseed != time.Second || Stage3OversizeFrame != 100<<20 || Stage3VsockFlood != 1000 {
		t.Fatal("stage 3 thresholds drifted")
	}
	if Stage4ADuration != 60*time.Minute || Stage4APods != 40 || Stage4AAdoptPasses != 500 ||
		Stage4ANodeKills != 10 || Stage4AReadopt != 2*time.Second || Stage4ASupervisorKills != 5 ||
		Stage4ASupervisorDetectP95 != 500*time.Millisecond || Stage4ASupervisorDetectMax != 2*time.Second ||
		Stage4AWedgedReclaim != 13*time.Second {
		t.Fatal("stage 4A thresholds drifted")
	}
	if Stage4BDuration != 24*time.Hour || Stage4BMinPods != 1000 || Stage4BCooldown != 10*time.Second ||
		Stage4BRSSDrift != 15<<20 || Stage4BUnreclaimedAPFS != 16<<20 || Stage4BMachPortSlack != 2 ||
		Stage4BMemoryPerVM != 18<<30 {
		t.Fatal("stage 4B thresholds drifted")
	}
}

func TestStageThresholdsFitFuzzerDeadlines(t *testing.T) {
	d := vzcontract.DefaultPhaseDeadlines()
	if Stage1ColdBootHard > d.ColdBoot {
		t.Fatalf("stage 1 hard cold boot %s is outside the fuzzer deadline %s", Stage1ColdBootHard, d.ColdBoot)
	}
	if Stage1StopMax > d.StopVM {
		t.Fatalf("stage 1 stop max %s is outside the fuzzer deadline %s", Stage1StopMax, d.StopVM)
	}
	if Stage1StartRunningP95 >= Stage1ColdBootP50 || Stage1ColdBootP50 > Stage1ColdBootP95 || Stage1ColdBootP95 > Stage1ColdBootHard {
		t.Fatal("stage 1 cold-boot percentiles are out of order")
	}
	if Stage1ClonefileP50 > Stage1ClonefileP95 || Stage1ClonefileP95 > Stage1ClonefileMax {
		t.Fatal("clonefile percentiles are out of order")
	}
	if Stage1StopP95 > Stage1StopMax {
		t.Fatal("stop percentiles are out of order")
	}
	if Stage4ASupervisorDetectP95 > Stage4ASupervisorDetectMax || Stage4ASupervisorDetectMax > Stage4AWedgedReclaim {
		t.Fatal("supervisor reclaim bounds are out of order")
	}
	if Stage3Concurrent+Stage3Sequential != Stage3Pods {
		t.Fatalf("stage 3 pods %d concurrent %d sequential %d", Stage3Pods, Stage3Concurrent, Stage3Sequential)
	}
	if NetIsolationSlots != 2 {
		t.Fatalf("net isolation slots %d", NetIsolationSlots)
	}
	if NetIsolationSlots != VMSlots {
		t.Fatalf("net isolation slots %d vm slots %d", NetIsolationSlots, VMSlots)
	}
	if NetIsolationMinBoots <= 300 {
		t.Fatalf("sequential boots %d, want more than 300", NetIsolationMinBoots)
	}
	if NetIsolationDHCPMACs != 256 {
		t.Fatalf("dhcp macs %d", NetIsolationDHCPMACs)
	}
	if NetIsolationGateway != "100.64.0.1" || NetIsolationResultVersion != 1 {
		t.Fatalf("gateway %s version %d", NetIsolationGateway, NetIsolationResultVersion)
	}
	if NetIsolationKubeletPort != 10250 || NetIsolationSSHPort != 22 || NetIsolationVNCPort != 5900 || NetIsolationMetadataPort != 80 {
		t.Fatal("forbidden ports drifted")
	}
}
