// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package recipe

import "slices"

// Order lists for each step the steps that it waits for, by their place. A step
// waits only for steps above it, so there are no circles.
func (r *Recipe) Order() [][]int { return order(r.Steps) }

func order(steps []Step) [][]int {
	places := make(map[string]int, len(steps))
	waits := make([][]int, len(steps))
	for i, step := range steps {
		for _, name := range step.Needs {
			if at, ok := places[name]; ok {
				waits[i] = append(waits[i], at)
			}
		}
		places[step.Name] = i
	}
	return waits
}

// Together reports which steps can run at the same time: neither of the two
// waits for the other, not even through a third one.
func Together(order [][]int) [][]bool {
	after := make([][]bool, len(order)) // after[i][j]: step i waits for step j.
	for i, waits := range order {
		after[i] = make([]bool, len(order))
		for _, at := range waits {
			after[i][at] = true
			for j, yes := range after[at] {
				after[i][j] = after[i][j] || yes
			}
		}
	}
	together := make([][]bool, len(order))
	for i := range order {
		together[i] = make([]bool, len(order))
		for j := range order {
			together[i][j] = i != j && !after[i][j] && !after[j][i]
		}
	}
	return together
}

// Width is the most steps that can run at the same time. By Dilworth's theorem,
// this is the smallest number of chains that contain every step, and a matching
// between each step and the next one in its chain finds that number.
func (r *Recipe) Width() int {
	together := Together(r.Order())
	before := make([]int, len(together)) // The step before this one in its chain.
	for i := range before {
		before[i] = -1
	}
	var join func(i int, seen []bool) bool
	join = func(i int, seen []bool) bool {
		for j := i + 1; j < len(together); j++ {
			if together[i][j] || seen[j] {
				continue
			}
			seen[j] = true
			if before[j] < 0 || join(before[j], seen) {
				before[j] = i
				return true
			}
		}
		return false
	}
	chains := len(together)
	for i := range together {
		if join(i, make([]bool, len(together))) {
			chains--
		}
	}
	return chains
}

// ends lists the steps that no other one waits for yet. A step that waits for
// them waits for all.
func ends(steps []Step) []string {
	names := []string{}
	for _, step := range steps {
		if !slices.ContainsFunc(steps, func(other Step) bool { return slices.Contains(other.Needs, step.Name) }) {
			names = append(names, step.Name)
		}
	}
	return names
}
