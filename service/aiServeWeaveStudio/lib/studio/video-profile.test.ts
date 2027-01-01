import assert from "node:assert/strict";
import test from "node:test";

import { ContractError } from "./contract.ts";
import { maxVideoDuration, parseVideoProfile, videoProblem, type VideoProfile, type VideoUse } from "./video-profile.ts";

const wire = { resolutions: ["720p", "1080p"], ratios: ["16:9", "9:16"], min_duration: 2, max_duration: 15, default_duration: 5 };
const text2video = parseVideoProfile({ ...wire, max_audios: 1 }) as VideoProfile;
const image2video = parseVideoProfile({ ...wire, ratios: null, first_frame: "required", last_frame: true, max_audios: 1 }) as VideoProfile;
const reference2video = parseVideoProfile({ ...wire, first_frame: "optional", max_references: 5, max_reference_video_duration: 10 }) as VideoProfile;
const settings = (patch: Partial<VideoUse> = {}): VideoUse => ({ firstFrame: false, lastFrame: false, images: 0, imageLinks: [], videoLinks: [], audioLinks: [], ...patch });
const field = (profile: VideoProfile, patch: Partial<VideoUse>) => videoProblem(profile, settings(patch))?.field ?? null;

test("a profile is read, and a malformed one refused", () => {
  assert.deepEqual(reference2video, {
    resolutions: ["720p", "1080p"], ratios: ["16:9", "9:16"], minDuration: 2, maxDuration: 15, defaultDuration: 5,
    firstFrame: "optional", lastFrame: false, maxReferences: 5, maxReferenceVideoDuration: 10, maxAudios: 0,
  });
  assert.equal(parseVideoProfile(undefined), undefined);
  for (const bad of [[], { ...wire, resolutions: [] }, { ...wire, min_duration: 20 }, { ...wire, first_frame: "maybe" }, { ...wire, max_duration: "15" }]) {
    assert.throws(() => parseVideoProfile(bad), ContractError, JSON.stringify(bad));
  }
});

test("videoProblem names the setting a model cannot honour", () => {
  assert.equal(videoProblem(text2video, settings()), null);
  assert.equal(videoProblem(text2video, settings({ resolution: "1080p", ratio: "9:16", duration: 15, generateAudio: true, outputFormat: "mp4", audioLinks: ["https://e.com/a.mp3"] })), null);
  assert.equal(field(text2video, { resolution: "480p" }), "resolution");
  assert.equal(field(text2video, { ratio: "21:9" }), "ratio");
  assert.equal(field(text2video, { ratio: "adaptive" }), "ratio");
  assert.equal(field(text2video, { duration: 16 }), "duration");
  assert.equal(field(text2video, { duration: -1 }), "duration");
  assert.equal(field(text2video, { generateAudio: false }), "generate_audio");
  assert.equal(field(text2video, { outputFormat: "mov" }), "output_format");
  assert.equal(field(text2video, { firstFrame: true }), "first_frame");
  assert.equal(field(text2video, { images: 1 }), "reference_images");
  assert.equal(field(text2video, { audioLinks: ["asset://a"] }), "reference_audio_urls");
  assert.equal(field(text2video, { audioLinks: ["https://e.com/a.mp3", "https://e.com/b.mp3"] }), "reference_audio_urls");
});

test("frames and references follow the kind of model", () => {
  assert.deepEqual([field(image2video, {}), field(image2video, { firstFrame: true, lastFrame: true, ratio: "adaptive" }), field(image2video, { firstFrame: true, ratio: "16:9" })], ["first_frame", null, "ratio"]);
  assert.equal(field(reference2video, {}), "reference_images");
  assert.equal(videoProblem(reference2video, settings(), false), null, "what is not chosen yet is not a problem");
  assert.equal(videoProblem(reference2video, settings())?.missing, true);
  assert.equal(field(reference2video, { images: 3, videoLinks: ["https://e.com/a.mp4", "https://e.com/b.mp4"] }), null);
  assert.equal(field(reference2video, { images: 6 }), "reference_images");
  // A reference video shortens the longest video.
  // 参考视频会缩短最长时长。
  assert.equal(maxVideoDuration(reference2video, 0), 15);
  assert.equal(field(reference2video, { images: 1, duration: 12 }), null);
  assert.equal(field(reference2video, { videoLinks: ["https://e.com/a.mp4"], duration: 12 }), "duration");
});
