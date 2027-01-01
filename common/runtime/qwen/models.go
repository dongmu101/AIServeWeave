package qwen

import (
	"regexp"
	"strings"

	"AIServeWeave/common/runtime"
)

// class is what a model is served as. It decides the model's capabilities
// and the endpoint a request goes to.
//
// class 是模型以何种方式提供服务。它决定模型的能力以及请求走哪个端点。
type class int

const (
	classChat class = iota
	classEmbedding
	classRerank
	classImage
	classVideo
	// classUnsupported is a media family this adapter has no client for.
	// classUnsupported 是本适配器没有对应客户端的媒体模型族。
	classUnsupported
)

// The families below follow Alibaba Cloud's references, last checked on
// 2027-01-01. A model outside them is not guessed at: a wrong guess on an
// image or video model is a paid request.
//
// 以下模型族依据阿里云文档，最近一次核对为 2027-01-01。不在其中的模型不做猜测：图像或
// 视频模型猜错就是一次付费请求。
var (
	imageFamilies = []string{"qwen-image-2.0", "wan2.7-image"}
	rerankModels  = []string{"qwen3-rerank", "qwen3.7-text-rerank"}
	mediaPrefixes = []string{"flux-", "happyhorse", "happyoyster", "happywan", "qwen-image", "stable-diffusion", "wan", "z-image"}
)

// dashScopeHost is a host of Alibaba Cloud's shared DashScope domains
// ("dashscope.aliyuncs.com", "dashscope-intl.aliyuncs.com",
// "cn-hongkong.dashscope.aliyuncs.com"), as opposed to a workspace's own
// ("{WorkspaceId}.cn-beijing.maas.aliyuncs.com").
//
// dashScopeHost 是阿里云共用的 DashScope 域名（"dashscope.aliyuncs.com"、
// "dashscope-intl.aliyuncs.com"、"cn-hongkong.dashscope.aliyuncs.com"）之一，区别于业务空间
// 专属域名（"{WorkspaceId}.cn-beijing.maas.aliyuncs.com"）。
var dashScopeHost = regexp.MustCompile(`(?i)^([a-z0-9-]+\.)?dashscope(-[a-z0-9]+)?\.aliyuncs\.com$`)

// workspaceOnly reports whether Alibaba Cloud serves id on a workspace's own
// domain but not on the shared DashScope ones.
//
// workspaceOnly 报告阿里云是否只在业务空间专属域名上提供 id，而不在共用的 DashScope 域名
// 上提供。
func workspaceOnly(id string) bool {
	return hasFamily(strings.ToLower(id), []string{"happywan"})
}

func hasFamily(id string, families []string) bool {
	for _, family := range families {
		if id == family || strings.HasPrefix(id, family+"-") {
			return true
		}
	}
	return false
}

func classify(id string) class {
	id = strings.ToLower(id)
	if _, ok := runtime.VideoModelProfile(id); ok {
		return classVideo
	}
	switch {
	case hasFamily(id, imageFamilies):
		return classImage
	case hasFamily(id, rerankModels):
		return classRerank
	case strings.HasPrefix(id, "text-embedding-"):
		return classEmbedding
	}
	for _, prefix := range mediaPrefixes {
		if strings.HasPrefix(id, prefix) {
			return classUnsupported
		}
	}
	return classChat
}

// unserved reports whether a catalogue entry of classChat is not a chat
// model: speech, translation, OCR and moderation families. An operator who
// declares such a model explicitly still gets it as a chat model.
//
// unserved 报告目录中归为 classChat 的条目是否并非聊天模型：语音、翻译、OCR 与审核
// 模型族。运维显式声明这类模型时，仍按聊天模型发布。
func unserved(id string) bool {
	id = strings.ToLower(id)
	for _, prefix := range []string{"ccai-", "cosyvoice", "fun-asr", "paraformer", "qwen-mt-", "qwen-tts", "qwen3-tts", "sambert",
		"sensevoice", "speech-", "tongyi-tingwu"} {
		if strings.HasPrefix(id, prefix) {
			return true
		}
	}
	for _, part := range []string{"-asr", "-captioner", "embedding", "livetranslate", "moderation", "-ocr", "realtime", "rerank", "-s2s", "-tts"} {
		if strings.Contains(id, part) {
			return true
		}
	}
	return false
}

// capabilities is what each class adds to a model.
// capabilities 是每一类给模型带来的能力。
var capabilities = map[class][]runtime.Capability{
	classEmbedding: {runtime.CapabilityEmbeddings},
	classRerank:    {runtime.CapabilityRerank},
	classImage:     {runtime.CapabilityImageGeneration, runtime.CapabilityImageEdit},
	classVideo:     {runtime.CapabilityVideoGeneration},
}

// modelCapabilities narrows the runtime-level set to one model. A chat model
// keeps it, minus the media operations only their own classes have; any
// other class keeps nothing but its own operations, unless the operator
// declared one unsupported.
//
// modelCapabilities 把运行时级能力收窄到单个模型。聊天模型保留它，但去掉只属于媒体类
// 的操作；其他类只保留自己的操作，运维声明为不支持的除外。
func modelCapabilities(caps runtime.CapabilitySet, c class) runtime.CapabilitySet {
	out := make(runtime.CapabilitySet, len(caps)+2)
	deny := func(capability runtime.Capability) {
		out[capability] = runtime.CapabilityEvidence{Capability: capability, Level: runtime.SupportUnsupported, Source: runtime.SourceRuntimeProfile}
	}
	for capability, evidence := range caps {
		if c == classChat {
			out[capability] = evidence
		} else {
			deny(capability)
		}
	}
	if c == classChat {
		for _, media := range []class{classImage, classVideo} {
			for _, capability := range capabilities[media] {
				deny(capability)
			}
		}
		return out
	}
	for _, capability := range capabilities[c] {
		if caps.Resolve(capability).Level == runtime.SupportUnsupported {
			continue
		}
		out[capability] = runtime.CapabilityEvidence{Capability: capability, Level: runtime.SupportSupported, Source: runtime.SourceRuntimeProfile,
			Detail: "Alibaba Cloud Model Studio documents this model family for it"}
	}
	return out
}
