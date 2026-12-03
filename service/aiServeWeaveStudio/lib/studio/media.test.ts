import assert from "node:assert/strict";
import { test } from "node:test";

import { isReferenceLink } from "./flows.ts";
import { jsonToVideoForm, newVideoForm, videoParams } from "./media.ts";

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
