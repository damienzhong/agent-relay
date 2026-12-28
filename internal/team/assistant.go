package team

import "sync/atomic"

// modelNames resolves a custom model's name by its internal ID; set once at
// startup (SetModelNames). A member on a custom model is shown by the
// model's name everywhere (第 6 版: 成员卡片、「谁来验收」、交接记录、任务包
// 和报告里，成员的工具也写名字), read each time so a rename shows at once.
var modelNames atomic.Value // func(string) string

// SetModelNames sets how custom model names are read.
func SetModelNames(f func(id string) string) { modelNames.Store(f) }

// DeletedModel is a deleted custom model's name.
const DeletedModel = "已删除的 AI 助手"

// Assistant is the AI assistant a member works with: the custom model's
// name for tool custom, else the CLI's.
func Assistant(tool, model string) string {
	if tool != "custom" {
		return toolName(tool)
	}
	if f, ok := modelNames.Load().(func(string) string); ok && f != nil {
		if n := f(model); n != "" {
			return n
		}
	}
	return DeletedModel
}

// ModelText is the model part of a member's line: a CLI's model ID (or
// 默认模型) with its effort; for a custom model only the effort, since the
// name already says the model (「沿用 名字 的设置」 when the member sets none).
func ModelText(tool, model, effort string) string {
	if tool == "custom" {
		if effort == "" {
			return "沿用 " + Assistant(tool, model) + " 的设置"
		}
		return "强度 " + effort
	}
	if model == "" {
		model = "默认模型"
	}
	if effort != "" {
		model += " · " + effort
	}
	return model
}
