import assert from "node:assert/strict";
import { test } from "node:test";

import type { VideoModel } from "./flow-catalog.ts";
import { isReferenceLink, parseRun } from "./flows.ts";
import { parseVideoProfile, videoProblem } from "./video-profile.ts";
import {
  buildGenerationBody, costText, emptySlots, fitVideo, generationErrors, historyEntry, imageEntryForm, imageParams, imageReferencesTooLarge, jsonToImageForm, mediaErrorText, mediaRunErrorText,
  jsonToVideoForm, newImageForm, newVideoForm, slotEntries, videoCost, videoParams, videoUse, type Slot,
} from "./media.ts";

test("videoParams always sends the output format, mp4 by default", () => {
  const form = { ...newVideoForm(), model: "seedance", prompt: "rain" };
  assert.equal(videoParams(form).output_format, "mp4");
  assert.equal(videoParams({ ...form, outputFormat: "mov" }).output_format, "mov");
});

test("jsonToVideoForm reads output_format and refuses an unknown one", () => {
  const read = jsonToVideoForm(JSON.stringify({ model: "seedance", prompt: "rain", output_format: "mov" }));
  assert.equal(read.ok && read.form.outputFormat, "mov");
  const omitted = jsonToVideoForm(JSON.stringify({ model: "seedance", prompt: "rain" }));
  assert.equal(omitted.ok && omitted.form.outputFormat, "mp4");
  const bad = jsonToVideoForm(JSON.stringify({ model: "seedance", prompt: "rain", output_format: "avi" }));
  assert.equal(bad.ok, false);
});

test("videoParams sends reference links only when there are some", () => {
  const form = { ...newVideoForm(), model: "seedance", prompt: "rain" };
  assert.equal("reference_video_urls" in videoParams(form), false);
  const params = videoParams({ ...form, imageLinks: ["https://example.com/a.png"], videoLinks: ["asset://asset-1"], audioLinks: ["https://example.com/a.mp3"] });
  assert.deepEqual(params.reference_image_urls, ["https://example.com/a.png"]);
  assert.deepEqual(params.reference_video_urls, ["asset://asset-1"]);
  assert.deepEqual(params.reference_audio_urls, ["https://example.com/a.mp3"]);
});

test("jsonToVideoForm reads reference links and refuses a bad one", () => {
  const read = jsonToVideoForm(JSON.stringify({ model: "seedance", prompt: "rain", reference_video_urls: ["https://example.com/a.mp4"] }));
  assert.deepEqual(read.ok && read.form.videoLinks, ["https://example.com/a.mp4"]);
  assert.deepEqual(read.ok && read.form.audioLinks, []);
  for (const bad of [["ftp://example.com/a.mp4"], ["https://example.com/a b.mp4"], ["https://{{x}}"], "https://example.com/a.mp4"]) {
    assert.equal(jsonToVideoForm(JSON.stringify({ model: "seedance", prompt: "rain", reference_video_urls: bad })).ok, false);
  }
});

test("isReferenceLink takes http(s) URLs with a host and asset ids", () => {
  for (const ok of ["https://example.com/a.png", "HTTP://example.com", "asset://asset-20260506174848-zzmc8"]) assert.equal(isReferenceLink(ok), true, ok);
  for (const bad of ["", "example.com/a.png", "https:///a.png", "asset://", "data:image/png;base64,AA", "https://example.com/{{x}}", " https://example.com"]) {
    assert.equal(isReferenceLink(bad), false, bad);
  }
});

test("imageParams sends the size with or without a model", () => {
  const form = { ...newImageForm(), prompt: "rain", size: "1024x576" };
  assert.deepEqual(imageParams(form), { prompt: "rain", size: "1024x576" });
  assert.deepEqual(imageParams({ ...form, model: "codex-image" }), { model: "codex-image", prompt: "rain", size: "1024x576" });
  assert.deepEqual(imageParams({ ...form, model: "codex-image", size: "" }), { model: "codex-image", prompt: "rain" });
});

test("jsonToImageForm takes a size with a model, and still refuses a bad size", () => {
  const read = jsonToImageForm(JSON.stringify({ model: "codex-image", prompt: "rain", size: "2048x1152" }));
  assert.deepEqual(read, { ok: true, form: { model: "codex-image", prompt: "rain", size: "2048x1152", count: 1 } });
  assert.equal(jsonToImageForm(JSON.stringify({ model: "codex-image", prompt: "rain", size: "big" })).ok, false);
});

const file = (name: string, bytes: number) => new File([new Uint8Array(bytes)], name, { type: "image/png" });

test("buildGenerationBody sends an image's reference images as ref_N, uploaded or reused", async () => {
  const params = { model: "codex-image", prompt: "rain" };
  assert.deepEqual(buildGenerationBody("image", params), { kind: "image", params });
  const reused: Slot = { kind: "reuse", runId: "frn_abc", artifactId: "art_1", filename: "a.png" };
  assert.deepEqual(buildGenerationBody("image", params, { ...emptySlots(), refs: [reused] }), { kind: "image", params, inputs: { ref_1: { run_id: "frn_abc", artifact_id: "art_1" } } });

  const body = buildGenerationBody("image", params, { ...emptySlots(), refs: [reused, { kind: "upload", file: file("b.png", 3) }] });
  assert.ok(body instanceof FormData);
  assert.deepEqual(JSON.parse(body.get("request") as string), { kind: "image", params, inputs: { ref_1: { run_id: "frn_abc", artifact_id: "art_1" } } });
  const sent = body.get("ref_2") as File;
  assert.equal(sent.name, "b.png");
  assert.equal(sent.size, 3);
});

test("an image takes up to 16 reference images and no frames; a video up to 10 and its frames", () => {
  const refs: Slot[] = Array.from({ length: 20 }, (_, i) => ({ kind: "reuse", runId: "frn_abc", artifactId: `art_${i}`, filename: "" }));
  const frame: Slot = { kind: "reuse", runId: "frn_abc", artifactId: "frame", filename: "" };
  const slots = { firstFrame: frame, lastFrame: null, refs };
  const image = slotEntries(slots, "image").map(([name]) => name);
  assert.equal(image.length, 16);
  assert.equal(image[0], "ref_1");
  assert.equal(image[15], "ref_16");
  const video = slotEntries(slots).map(([name]) => name);
  assert.deepEqual(video.slice(0, 2), ["first_frame", "ref_1"]);
  assert.equal(video.length, 11);
});

test("imageReferencesTooLarge counts only the files to upload, up to 24 MiB together", () => {
  const reused: Slot = { kind: "reuse", runId: "frn_abc", artifactId: "art_1", filename: "" };
  const half = 12 * 1024 * 1024;
  assert.equal(imageReferencesTooLarge([reused, { kind: "upload", file: file("a.png", half) }, { kind: "upload", file: file("b.png", half) }]), false);
  assert.equal(imageReferencesTooLarge([{ kind: "upload", file: file("a.png", half) }, { kind: "upload", file: file("b.png", half + 1) }]), true);
  assert.equal(imageReferencesTooLarge([]), false);
});

function imageRun(inputs: Record<string, unknown>, config: Record<string, unknown>) {
  return parseRun({
    id: "frn_run1",
    kind: "image",
    status: "succeeded",
    inputs,
    draft_definition: { inputs: [], nodes: [{ id: "image_1", type: "image_generation", config }], edges: [], outputs: [] },
  });
}

test("historyEntry reads an image's reference images and size, and imageEntryForm restores them", () => {
  const run = imageRun(
    { prompt: "rain", ref_2: { artifact_id: "art_b", filename: "b.png" }, ref_1: { artifact_id: "art_a", filename: "a.png" }, ref_3: { artifact_id: "bad id!" } },
    { model: "codex-image", prompt: "{{inputs.prompt}}", size: "1024x576", reference_images: ["{{inputs.ref_1}}", "{{inputs.ref_2}}"] },
  );
  const entry = historyEntry(run);
  assert.deepEqual(entry.params, { prompt: "rain", model: "codex-image", size: "1024x576" });
  assert.deepEqual(entry.slots, {
    firstFrame: null,
    lastFrame: null,
    refs: [
      { kind: "reuse", runId: "frn_run1", artifactId: "art_a", filename: "a.png" },
      { kind: "reuse", runId: "frn_run1", artifactId: "art_b", filename: "b.png" },
    ],
  });
  assert.deepEqual(imageEntryForm(entry), { model: "codex-image", prompt: "rain", size: "1024x576", count: 1 });
  assert.deepEqual(buildGenerationBody("image", imageParams(imageEntryForm(entry)), entry.slots), {
    kind: "image",
    params: { model: "codex-image", prompt: "rain", size: "1024x576" },
    inputs: { ref_1: { run_id: "frn_run1", artifact_id: "art_a" }, ref_2: { run_id: "frn_run1", artifact_id: "art_b" } },
  });
  assert.deepEqual(historyEntry(imageRun({ prompt: "rain" }, { prompt: "x" })).slots, emptySlots());
});

test("the reference image errors have their own wording", () => {
  const fallback = () => "fallback";
  for (const code of ["image_reference_unsupported", "image_reference_too_large", "image_missing"]) {
    assert.notEqual(mediaRunErrorText(code), "出了点问题。", code);
    assert.notEqual(mediaErrorText(code, fallback), "fallback", code);
  }
  assert.match(mediaErrorText("image_reference_unsupported", fallback), /不支持参考图/);
  assert.match(mediaRunErrorText("image_reference_too_large"), /24 MiB/);
});

const limits = { resolutions: ["720p", "1080p"], ratios: ["16:9", "9:16"], min_duration: 2, max_duration: 15, default_duration: 5 };

test("fitVideo sends only what the model takes and keeps the form's choices", () => {
  const frame: Slot = { kind: "upload", file: new File(["x"], "a.png", { type: "image/png" }) };
  const chosen = {
    form: { ...newVideoForm(), model: "m", prompt: "rain", resolution: "4k" as const, ratio: "21:9" as const, duration: -1, generateAudio: false, outputFormat: "mov" as const, videoLinks: ["https://e.com/a.mp4"], audioLinks: ["https://e.com/a.mp3"] },
    slots: { firstFrame: frame, lastFrame: frame, refs: [frame] },
  };
  assert.deepEqual(fitVideo(chosen, undefined), chosen, "an Ark model takes the form as it is");

  const text = fitVideo(chosen, parseVideoProfile(limits));
  assert.deepEqual(videoParams(text.form), { model: "m", prompt: "rain", resolution: "720p", ratio: "16:9", duration: 5, generate_audio: true, watermark: false, output_format: "mp4" });
  assert.deepEqual(text.slots, emptySlots());

  const image = fitVideo(chosen, parseVideoProfile({ ...limits, ratios: [], first_frame: "required", last_frame: true, max_audios: 1 }));
  assert.equal(image.form.ratio, "adaptive");
  assert.deepEqual([image.slots.firstFrame, image.slots.lastFrame, image.slots.refs.length, image.form.audioLinks.length], [frame, frame, 0, 1]);

  const referenceProfile = parseVideoProfile({ ...limits, first_frame: "optional", max_references: 5, max_reference_video_duration: 10 });
  const reference = fitVideo({ ...chosen, form: { ...chosen.form, duration: 15 } }, referenceProfile);
  assert.equal(reference.form.duration, 10, "a reference video shortens the video");
  for (const [profile, fitted] of [[parseVideoProfile(limits), text], [referenceProfile, reference]] as const) assert.equal(videoProblem(profile!, videoUse(fitted)), null);
  assert.equal(chosen.slots.refs.length, 1);

  const free = fitVideo(chosen, parseVideoProfile({ ...limits, auto_duration: true, audio_optional: true }));
  assert.deepEqual([free.form.duration, free.form.generateAudio], [-1, false], "automatic length and no audio are kept by a model that takes them");
});

test("videoCost charges a node's model by the second at its resolution", () => {
  const form = { ...newVideoForm(), duration: 10 };
  const model: VideoModel = { id: "wan", name: "Wan", source: "platform", unit: "second", secondMicroPerM: { "720p": 100_000_000_000 } };
  assert.equal(costText(videoCost(form, model, "")), "≈ 1 点");
  assert.equal(costText(videoCost({ ...form, videoLinks: ["https://e.com/a.mp4"] }, model, "")), "至少 1 点");
  assert.equal(costText(videoCost({ ...form, resolution: "1080p" }, model, "")), "未定价");
  // Who pays is the model's own: the tenant's Ark key does not make a platform node's model free.
  // 由谁付费取决于模型自身：租户的方舟 Key 不会让平台节点的模型免费。
  assert.equal(costText(videoCost(form, model, "tenant")), "≈ 1 点");
  assert.equal(costText(videoCost(form, { ...model, source: "tenant" }, "platform")), "自有 Key，不扣费");
  assert.equal(costText(videoCost(form, undefined, "tenant")), "自有 Key，不扣费");
  assert.deepEqual(videoCost(form, { id: "ark", name: "Ark", source: "platform", unit: "token" }, "platform"), { kind: "unknown" });
});

test("a setting the model refuses is worded for the form", () => {
  const errors = generationErrors([{ node: "video", field: "params.duration", code: "invalid_input" }, { node: "video", field: "inputs.first_frame", code: "required" }], (issue) => issue.code);
  assert.deepEqual(errors, { "params.duration": "所选模型不接受这个设置，请调整。", "inputs.first_frame": "required" });
});
