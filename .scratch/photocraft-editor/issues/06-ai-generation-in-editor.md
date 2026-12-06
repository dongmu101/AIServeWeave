# 06 AI 生成接入编辑器

Status: needs-triage
Blocked by: 04

## 内容

- 编辑页「AI 生成」：导出当前图像/图层/选区为参考图 → 调 Studio 生图（`POST /studio/v1/generations` kind=image，`ref_N`）→ 结果作为新图层/新文档导回编辑器。
- 选区/蒙版作为生成区域需要桥提供导出选区（第二步再评估）。

## Comments
