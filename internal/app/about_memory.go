package app

import (
	"os"
	"strconv"
	"strings"
)

func processTreeMemoryKiB(proc string, root int, proportional bool) uint64 {
	var total uint64
	var byParent map[int][]int
	pids := []int{root}
	seen := map[int]bool{root: true}
	for i := 0; i < len(pids); i++ {
		pid := pids[i]
		dir := proc + "/" + strconv.Itoa(pid)
		total += processMemoryKiB(dir, proportional)
		children := byParent[pid]
		if byParent == nil {
			var supported bool
			children, supported = threadChildren(dir)
			if !supported && pid == root {
				// Some Android kernels omit /proc/<pid>/task/<tid>/children.
				byParent = childrenByParent(proc)
				children = byParent[pid]
			}
		}
		for _, child := range children {
			if !seen[child] {
				seen[child] = true
				pids = append(pids, child)
			}
		}
	}
	return total
}

func threadChildren(dir string) ([]int, bool) {
	var children []int
	supported := false
	// Linux lists children under the thread that started them.
	tasks, _ := os.ReadDir(dir + "/task")
	for _, task := range tasks {
		data, err := os.ReadFile(dir + "/task/" + task.Name() + "/children")
		if err != nil {
			continue
		}
		supported = true
		for field := range strings.FieldsSeq(string(data)) {
			if pid, err := strconv.Atoi(field); err == nil && pid > 0 {
				children = append(children, pid)
			}
		}
	}
	return children, supported
}

func childrenByParent(proc string) map[int][]int {
	byParent := make(map[int][]int)
	entries, _ := os.ReadDir(proc)
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 {
			continue
		}
		data, err := os.ReadFile(proc + "/" + entry.Name() + "/stat")
		if err != nil {
			continue
		}
		stat := string(data)
		// The command name in parentheses can itself contain spaces and ')'.
		end := strings.LastIndexByte(stat, ')')
		fields := strings.Fields(stat[end+1:])
		if end < 0 || len(fields) < 2 {
			continue
		}
		if parent, err := strconv.Atoi(fields[1]); err == nil {
			byParent[parent] = append(byParent[parent], pid)
		}
	}
	return byParent
}

func processMemoryKiB(dir string, proportional bool) uint64 {
	if proportional {
		if data, err := os.ReadFile(dir + "/smaps_rollup"); err == nil {
			if pss := androidPSS(string(data)); pss > 0 {
				return pss
			}
		}
	}
	data, err := os.ReadFile(dir + "/statm")
	if fields := strings.Fields(string(data)); err == nil && len(fields) > 1 {
		if pages, err := strconv.ParseUint(fields[1], 10, 64); err == nil {
			return pages * uint64(os.Getpagesize()/1024)
		}
	}
	return 0
}

func androidPSS(rollup string) uint64 {
	for line := range strings.Lines(rollup) {
		fields := strings.Fields(line)
		if len(fields) == 3 && fields[0] == "Pss:" && fields[2] == "kB" {
			if pss, err := strconv.ParseUint(fields[1], 10, 64); err == nil {
				return pss
			}
		}
	}
	return 0
}
