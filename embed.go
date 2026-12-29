package wordbox

import "embed"

// SkillFS 内嵌 pi skill 模板（skills/wordbox），由 `wordbox skill install` 渲染安装。
//
//go:embed all:skills/wordbox
var SkillFS embed.FS
