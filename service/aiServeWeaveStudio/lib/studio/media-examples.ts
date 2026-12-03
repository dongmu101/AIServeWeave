import { imageSize, newImageForm, newVideoForm, type ImageForm, type VideoForm } from "./media.ts";

/**
 * The examples an empty media page offers. An example carries everything but
 * the model, which stays the one chosen. media is the path of a picture or a
 * video under public/ (say "/media-examples/rain.mp4"); without one the card
 * shows its colours.
 *
 * 空的媒体页提供的示例。示例带有除模型以外的全部参数，模型保持当前所选。media 是 public/
 * 下图片或视频的路径（例如 "/media-examples/rain.mp4"）；没有时卡片展示渐变色。
 */
export interface MediaExample<F> {
  title: string;
  tags: string[];
  form: Omit<F, "model"> & { prompt: string };
  media?: string;
  /** Tailwind gradient classes behind the text / 文字背后的 Tailwind 渐变类 */
  tone: string;
}

function image(title: string, prompt: string, resolution: "1k" | "2k", ratio: "1:1" | "16:9" | "3:4", tone: string): MediaExample<ImageForm> {
  const { count } = newImageForm();
  return { title, tags: [resolution, ratio], form: { prompt, size: imageSize(resolution, ratio), count }, tone };
}

function video(title: string, prompt: string, ratio: VideoForm["ratio"], duration: number, tone: string): MediaExample<VideoForm> {
  const { resolution, generateAudio, watermark, outputFormat, imageLinks, videoLinks, audioLinks } = newVideoForm();
  return { title, tags: ["文生视频", ratio, resolution, `${duration}s`], form: { prompt, ratio, duration, resolution, generateAudio, watermark, outputFormat, imageLinks, videoLinks, audioLinks }, tone };
}

export const IMAGE_EXAMPLES: MediaExample<ImageForm>[] = [
  image("晨雾中的山谷", "清晨薄雾笼罩的山谷，一条小河蜿蜒穿过松林，远山层叠，柔和的金色侧光，电影感广角镜头，细节丰富。", "1k", "16:9", "from-emerald-700 via-teal-800 to-slate-900"),
  image("极简产品海报", "一只哑光白色陶瓷咖啡杯放在浅灰色石台上，背景是柔和的米色渐变，单侧窗光，干净的商业产品摄影，留白充足。", "1k", "1:1", "from-stone-500 via-stone-600 to-stone-800"),
  image("手绘城市角落", "雨后的老城小巷，水彩手绘风格，路面倒映着暖色灯光，门口摆着绿植和一辆自行车，色彩清新，笔触明显。", "1k", "3:4", "from-amber-600 via-rose-700 to-indigo-900"),
];

export const VIDEO_EXAMPLES: MediaExample<VideoForm>[] = [
  video("海边奔跑的小狗", "一只金毛小狗沿着日落时分的海滩奔跑，浪花溅起，低机位跟拍，逆光勾勒毛发轮廓，伴随海浪声。", "16:9", 5, "from-orange-500 via-rose-600 to-indigo-900"),
  video("手冲咖啡特写", "微距镜头：热水缓缓注入滤杯，咖啡粉膨胀冒泡，蒸汽升起，镜头慢慢拉远露出木质吧台，伴随注水声。", "9:16", 6, "from-amber-700 via-stone-700 to-stone-900"),
  video("城市从黄昏到入夜", "固定机位延时：城市天际线从黄昏过渡到夜晚，窗户灯光逐一亮起，车流拉出光轨，天空由橙转为深蓝。", "16:9", 8, "from-sky-600 via-indigo-700 to-slate-900"),
];
