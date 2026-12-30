package workspace

import (
	"fmt"
	"path"
	"sort"
	"strings"
	"time"
)

// 分页只排序副本，避免改变缓存和后台持久化使用的扫描顺序。
func formatProjectMapPage(r *ProjectMapResult, o ProjectMapOptions) string {
	nodes := append([]ProjectMapNode(nil), r.Nodes...)
	sort.SliceStable(nodes, func(i, j int) bool {
		if nodes[i].Depth != nodes[j].Depth {
			return nodes[i].Depth < nodes[j].Depth
		}
		return nodes[i].Kind == "dir" && nodes[j].Kind != "dir"
	})
	r.Truncated = true
	n := len(nodes)
	start := min(o.Offset, n)
	maxDepth := 0
	if n > 0 {
		maxDepth = nodes[n-1].Depth
	}
	base := fmt.Sprintf("freshness: %s\ncache: %s\ntruncated: true", r.GeneratedAt.Format(time.RFC3339), r.CacheState)
	if o.GitHead != "" {
		base += "\ngit: " + shortGitHead(o.GitHead)
	}
	if len(r.Degraded) > 0 {
		base += fmt.Sprintf(" degraded=%d", len(r.Degraded))
	}
	if r.scanTruncated {
		base += "\nreason=" + r.scanReasons + " total=unknown 缩小path或用dir_list"
	}
	base += fmt.Sprintf("\ndepth=%d scanned_max=%d offset=%d scanned=%d", o.Depth, maxDepth, o.Offset, n)
	// 每页独立显示父路径；链接只沿用扫描器产生的分类，不展示目标。
	lines := make([]string, 0, n-start)
	for _, node := range nodes[start:] {
		prefix := strings.TrimSuffix(node.Path, path.Base(node.Path))
		lines = append(lines, sanitizeProjectMapLabel(prefix)+node.Label)
	}
	render := func(count int, compact bool) string {
		end := start + count
		depth := 0
		if count > 0 {
			depth = nodes[end-1].Depth
		}
		text := fmt.Sprintf("%s returned=%d remaining=%d page_max=%d has_more=%t\n不完整，勿据此断言不存在", base, count, n-end, depth, end < n)
		if r.BudgetTruncated || end < n {
			text += " token_budget 已按 token 预算裁剪"
		} else {
			text += " offset_page"
		}
		if end < n {
			first := sanitizeProjectMapLabel(nodes[end].Path)
			if compact && len([]rune(first)) > 12 {
				first = string([]rune(first)[:12]) + "…"
			}
			text += fmt.Sprintf("\nfirst=%q (%s) project_map", first, nodes[end].Kind)
			if count > 0 {
				text += fmt.Sprintf(" 同参改offset，next_offset=%d", end)
				if o.MaxTokens >= DefaultProjectMapTokens {
					text += "\n待查示例:"
					for _, node := range nodes[end:min(end+3, n)] {
						text += fmt.Sprintf(" %.32q", sanitizeProjectMapLabel(node.Path))
					}
					text += "；可用dir_list查子目录、grep定位、file_read核实"
				}
			} else {
				text += " max_tokens=4000 或dir_list"
			}
		} else if o.Offset > n {
			text += " 越界，project_map offset=0"
		} else {
			text += " 需查更深用dir_list"
		}
		if count > 0 {
			text += "\ndirectory map:\n" + strings.Join(lines[:count], "\n")
		}
		return text
	}
	// 把提示与节点一起计费。先保证至少一行，长路径预览可以缩短。
	compact := o.Estimate(render(min(1, len(lines)), false)) > o.MaxTokens
	// 预留一部分预算给范围、过滤条件和关键入口，不让长项目列表挤掉正文。
	var contextLines string
	reserve := min(o.MaxTokens/4, o.MaxTokens-o.Estimate(render(min(1, len(lines)), compact)))
	add := func(line string) {
		if candidate := contextLines + line + "\n"; o.Estimate(candidate) <= reserve {
			contextLines = candidate
		}
	}
	add("root: " + sanitizeProjectMapLabel(o.DisplayRoot))
	add(fmt.Sprintf("include_files=%t follow_links=%t", o.IncludeFiles, o.FollowLinks))
	add("忽略.git/.walle、依赖、构建、秘密与二进制；更深未知")
	for _, reason := range r.Degraded {
		add("degraded: " + reason)
	}
	if start == 0 && o.MaxTokens >= DefaultProjectMapTokens {
		for _, entry := range r.Entrypoints {
			add("entrypoint: " + sanitizeProjectMapLabel(entry))
		}
		for _, project := range r.Projects {
			add("project: " + sanitizeProjectMapLabel(project.Path) + ": " + project.Kind + " " + project.PackageManager)
		}
	}
	// first 路径长度可变，带预览的输出大小不单调。对纯正文二分，再为提示回退。
	count := sort.Search(len(lines), func(i int) bool {
		return o.Estimate(contextLines+base+strings.Join(lines[:i+1], "\n")) > o.MaxTokens
	})
	for ; count >= 0; count-- {
		for _, short := range []bool{false, true} {
			text := contextLines + render(count, short)
			if o.Estimate(text) > o.MaxTokens {
				continue
			}
			r.BudgetTruncated = r.BudgetTruncated || start+count < n
			return text
		}
	}
	return compactProjectMapPage(r, o, nodes, start)
}

// 极小预算下不要返回不推进的 next_offset。
func compactProjectMapPage(r *ProjectMapResult, o ProjectMapOptions, nodes []ProjectMapNode, start int) string {
	r.BudgetTruncated = true
	text := fmt.Sprintf("freshness: %s cache: %s truncated: true token_budget %s degraded=%d\noffset=%d returned=0 scanned=%d remaining=%d", r.GeneratedAt.UTC().Format(time.RFC3339), r.CacheState, r.scanReasons, len(r.Degraded), o.Offset, len(nodes), len(nodes)-start)
	if o.GitHead != "" {
		text += " git:" + shortGitHead(o.GitHead)
	}
	if r.scanTruncated {
		text += " total=unknown"
	}
	text += "\n不完整 project_map max_tokens=4000 或dir_list"
	if o.Estimate(text) > o.MaxTokens {
		text = strings.Replace(text, "project_map max_tokens=4000 或", "", 1)
	}
	if start < len(nodes) {
		first := []rune(sanitizeProjectMapLabel(nodes[start].Path))
		for size := min(len(first), 32); size > 0; size-- {
			if candidate := text + " first=" + string(first[:size]); o.Estimate(candidate) <= o.MaxTokens {
				return candidate
			}
		}
	}
	return text
}
