/*
   Copyright 2026 Docker Compose CLI authors

   Licensed under the Apache License, Version 2.0 (the "License");
   you may not use this file except in compliance with the License.
   You may obtain a copy of the License at

       http://www.apache.org/licenses/LICENSE-2.0

   Unless required by applicable law or agreed to in writing, software
   distributed under the License is distributed on an "AS IS" BASIS,
   WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
   See the License for the specific language governing permissions and
   limitations under the License.
*/

package sdk

import (
	"os"
	"slices"
	"sort"

	"go.yaml.in/yaml/v4"
)

// fileOrder is the order in which the services are first written under
// `services:` in the compose files (gap G14: types.Project keeps a map). Files
// that cannot be read or parsed contribute nothing; include: and extends: are
// not followed, so their services come after, alphabetically.
func fileOrder(files []string) []string {
	var order []string
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var doc yaml.Node
		if err := yaml.Unmarshal(data, &doc); err != nil || len(doc.Content) == 0 {
			continue
		}
		root := doc.Content[0]
		if root.Kind != yaml.MappingNode {
			continue
		}
		for i := 0; i+1 < len(root.Content); i += 2 {
			if root.Content[i].Value != "services" || root.Content[i+1].Kind != yaml.MappingNode {
				continue
			}
			svcs := root.Content[i+1]
			for j := 0; j+1 < len(svcs.Content); j += 2 {
				if name := svcs.Content[j].Value; !slices.Contains(order, name) {
					order = append(order, name)
				}
			}
		}
	}
	return order
}

// sortServices puts names in the order of the files, the others last in alphabetical order.
func sortServices(names, order []string) {
	idx := func(n string) int {
		if i := slices.Index(order, n); i >= 0 {
			return i
		}
		return len(order)
	}
	sort.SliceStable(names, func(a, b int) bool {
		ia, ib := idx(names[a]), idx(names[b])
		if ia != ib {
			return ia < ib
		}
		return names[a] < names[b]
	})
}
