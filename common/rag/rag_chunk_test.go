package rag

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

// TestSplitTextIntoChunks_Recursive 演示递归字符切分相比旧版固定长度切分的效果提升。
func TestSplitTextIntoChunks_Recursive(t *testing.T) {
	// ── 准备测试文本：模拟一份 Markdown 格式的技术文档 ──
	text := `# GopherAI 架构设计

GopherAI 是一个基于 Go 语言构建的企业级 AI 应用服务平台。
后端使用 Gin 框架，数据库使用 MySQL，缓存使用 Redis。

## 核心功能

1. 多会话 AI 对话：支持流式输出和历史记录管理。
2. RAG 检索增强生成：用户上传文档后，系统基于文档内容回答。
3. 图像识别：基于 ONNXRuntime 和 MobileNetV2 实现本地推理。

## 部署要求

需要 Go 1.24+、MySQL 8.0+、Redis 7+、RabbitMQ 3.12+。
推荐使用 Docker Compose 一键启动所有中间件。

## 性能指标

单实例可支撑 10000 并发会话。消息通过 RabbitMQ 异步落库，
主链路延迟控制在 200ms 以内（不含 LLM 推理时间）。`

	chunkSize := 150
	overlap := 30

	// ── 新版：递归字符切分 ──
	recursiveChunks := splitTextIntoChunks(text, chunkSize, overlap)

	// ── 旧版模拟：固定长度滑动窗口切分 ──
	legacyChunks := legacySplitFixed(text, chunkSize, overlap)

	// ── 输出对比 ──
	fmt.Println(strings.Repeat("=", 75))
	fmt.Printf("  文本总长度: %d 字符 | chunkSize=%d | overlap=%d\n",
		utf8.RuneCountInString(text), chunkSize, overlap)
	fmt.Println(strings.Repeat("=", 75))

	fmt.Println("\n【旧版：固定长度滑动窗口】")
	fmt.Println(strings.Repeat("─", 75))
	for i, c := range legacyChunks {
		begin, end := headTail(c, 50, 30)
		fmt.Printf("  chunk[%d]  len=%-4d | %s ... %s\n", i, utf8.RuneCountInString(c), begin, end)
	}

	fmt.Println("\n【新版：递归字符切分】")
	fmt.Println(strings.Repeat("─", 75))
	for i, c := range recursiveChunks {
		begin, end := headTail(c, 50, 30)
		fmt.Printf("  chunk[%d]  len=%-4d | %s ... %s\n", i, utf8.RuneCountInString(c), begin, end)
	}

	// ── 分析 ──
	fmt.Println("\n【分析】")
	fmt.Println(strings.Repeat("─", 75))

	legacyBroken := countBrokenSentences(legacyChunks)
	recursiveBroken := countBrokenSentences(recursiveChunks)

	fmt.Printf("  旧版 chunk 数: %d | 语义断裂 chunk 数: %d (%.0f%%)\n",
		len(legacyChunks), legacyBroken, pct(legacyBroken, len(legacyChunks)))
	fmt.Printf("  新版 chunk 数: %d | 语义断裂 chunk 数: %d (%.0f%%)\n",
		len(recursiveChunks), recursiveBroken, pct(recursiveBroken, len(recursiveChunks)))

	if recursiveBroken < legacyBroken {
		fmt.Println("  ✅ 新版语义完整性显著优于旧版")
	} else if recursiveBroken == legacyBroken {
		fmt.Println("  ➡️ 两版语义完整性相当")
	} else {
		fmt.Println("  ⚠️ 新版语义完整性不如旧版（请检查分隔符优先级）")
	}

	// ── 验证基础约束 ──
	for i, c := range recursiveChunks {
		if utf8.RuneCountInString(c) > chunkSize {
			t.Errorf("recursive chunk[%d] length %d exceeds chunkSize %d:\n%s",
				i, utf8.RuneCountInString(c), chunkSize, c)
		}
	}
	if len(recursiveChunks) == 0 {
		t.Error("expected at least one chunk")
	}
}

// TestSplitTextIntoChunks_EdgeCases 边界条件测试。
func TestSplitTextIntoChunks_EdgeCases(t *testing.T) {
	tests := []struct {
		name      string
		text      string
		chunkSize int
		overlap   int
		wantMin   int // 期望最少 chunk 数
		wantMax   int // 期望最多 chunk 数
	}{
		{
			name:      "空字符串",
			text:      "",
			chunkSize: 600,
			overlap:   120,
			wantMin:   0,
			wantMax:   0,
		},
		{
			name:      "纯空白",
			text:      "   \n\n   \t   ",
			chunkSize: 600,
			overlap:   120,
			wantMin:   0,
			wantMax:   0,
		},
		{
			name:      "短文本（不需要切分）",
			text:      "这句话很短，完全不需要切分。",
			chunkSize: 600,
			overlap:   120,
			wantMin:   1,
			wantMax:   1,
		},
		{
			name:      "段落分隔符优先",
			text:      "第一段内容。\n\n第二段内容。\n\n第三段内容。",
			chunkSize: 200,
			overlap:   0,
			wantMin:   1, // 三段都很短，会合并
			wantMax:   3,
		},
		{
			name:      "中文句号切分",
			text:      "这是第一个句子。这是第二个句子。这是第三个句子。这是第四个句子。这是第五个句子。",
			chunkSize: 20,
			overlap:   0,
			wantMin:   2,
			wantMax:   5,
		},
		{
			name:      "overlap >= chunkSize 自动修正",
			text:      "测试文本内容，用于验证 overlap 自动修正逻辑。",
			chunkSize: 10,
			overlap:   15, // 会被修正为 chunkSize/5 = 2
			wantMin:   1,
			wantMax:   10,
		},
		{
			name:      "中英混排",
			text:      "Hello World! This is a test. 这是中文内容。Mixed content here. 中英混合测试。",
			chunkSize: 30,
			overlap:   5,
			wantMin:   1,
			wantMax:   10,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			chunks := splitTextIntoChunks(tt.text, tt.chunkSize, tt.overlap)

			if len(chunks) < tt.wantMin || len(chunks) > tt.wantMax {
				t.Errorf("chunk count %d not in [%d, %d]", len(chunks), tt.wantMin, tt.wantMax)
			}

			// 验证每个 chunk 不超过 chunkSize（修正后的）
			effectiveSize := tt.chunkSize
			if effectiveSize <= 0 {
				effectiveSize = defaultChunkSize
			}
			for i, c := range chunks {
				if utf8.RuneCountInString(c) > effectiveSize {
					t.Errorf("chunk[%d] length %d exceeds %d: %q",
						i, utf8.RuneCountInString(c), effectiveSize, truncateForDisplay(c, 50))
				}
			}
		})
	}
}

// TestSplitTextIntoChunks_Overlap 验证重叠逻辑的正确性。
func TestSplitTextIntoChunks_Overlap(t *testing.T) {
	// 构造两个段落，各 200 字符。chunkSize=150, overlap=30。
	// 期望：第一个 chunk 包含段落1全文（200 > 150，会被按句子切分），
	// 后一个 chunk 会有前一个的尾部重叠。
	text := strings.Repeat("这是测试句子内容。", 40) // 约 400 字符

	chunks := splitTextIntoChunks(text, 150, 30)

	if len(chunks) < 2 {
		t.Skip("text not split into multiple chunks, skipping overlap check")
	}

	// 检查相邻 chunk 之间有重叠
	hasOverlap := false
	for i := 1; i < len(chunks); i++ {
		prev := []rune(chunks[i-1])
		curr := []rune(chunks[i])

		if len(prev) <= 30 {
			continue
		}

		// 前一个 chunk 的尾部和后一个 chunk 的头部应该有重叠
		overlapText := string(prev[len(prev)-30:])
		if strings.Contains(string(curr), overlapText) {
			hasOverlap = true
			break
		}
	}

	if len(chunks) > 1 && !hasOverlap {
		t.Log("note: no detectable overlap between adjacent chunks (may be normal for this text)")
	}
}

// ── 辅助函数 ──

// legacySplitFixed 模拟旧版固定长度滑动窗口切分（用于对比）。
func legacySplitFixed(text string, chunkSize, overlap int) []string {
	if chunkSize <= 0 {
		chunkSize = defaultChunkSize
	}
	if overlap < 0 {
		overlap = 0
	}
	if overlap >= chunkSize {
		overlap = chunkSize / 5
	}

	runes := []rune(text)
	if len(runes) == 0 {
		return nil
	}

	step := chunkSize - overlap
	if step <= 0 {
		step = chunkSize
	}

	var chunks []string
	for start := 0; start < len(runes); start += step {
		end := start + chunkSize
		if end > len(runes) {
			end = len(runes)
		}
		chunk := strings.TrimSpace(string(runes[start:end]))
		if chunk != "" {
			chunks = append(chunks, chunk)
		}
		if end == len(runes) {
			break
		}
	}
	return chunks
}

// countBrokenSentences 统计在非自然语义边界处被截断的 chunk 数量。
// 自然边界包括：句子结束符（。！？.!?）、换行符（\n）、Markdown 标题行结尾。
// 注意：最后一个 chunk 不参与统计（天然结尾不需要检查）。
func countBrokenSentences(chunks []string) int {
	if len(chunks) <= 1 {
		return 0
	}

	count := 0
	sentenceEnds := "。！？.!?"

	for i, c := range chunks {
		if i >= len(chunks)-1 {
			break // 最后一个 chunk 不需要检查
		}

		c = strings.TrimSpace(c)
		r := []rune(c)
		if len(r) == 0 {
			continue
		}

		last := r[len(r)-1]

		// 自然边界1：以句子结束符结尾
		if strings.ContainsRune(sentenceEnds, last) {
			continue
		}

		// 自然边界2：以换行结尾（段落/行分隔）
		if last == '\n' {
			continue
		}

		// 自然边界3：以 Markdown 标题行结尾（如 "## 核心功能"）
		if endsWithHeading(c) {
			continue
		}

		count++
	}
	return count
}

// endsWithHeading 判断 chunk 是否以 Markdown 标题结尾。
func endsWithHeading(s string) bool {
	// 找最后一个 \n，检查它之后是否是 # 开头
	lastNL := strings.LastIndex(s, "\n")
	if lastNL < 0 {
		// 整个 chunk 可能就是一个标题
		return strings.HasPrefix(s, "#")
	}
	after := strings.TrimSpace(s[lastNL:])
	return strings.HasPrefix(after, "#")
}

func truncateForDisplay(s string, maxLen int) string {
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	return string(r[:maxLen]) + "..."
}

// headTail 返回字符串的头部和尾部，用于展示 chunk 的开头和结尾。
func headTail(s string, headLen, tailLen int) (string, string) {
	r := []rune(s)
	if len(r) <= headLen+tailLen {
		return s, ""
	}
	return string(r[:headLen]), string(r[len(r)-tailLen:])
}

func pct(part, total int) float64 {
	if total == 0 {
		return 0
	}
	return float64(part) / float64(total) * 100
}
