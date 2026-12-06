//! AIServeWeave fork: the host bridge. A page that embeds the web app in an `<iframe>` of its
//! own origin, with `?embed=1`, drives it through `postMessage`: open image bytes, run engine
//! commands, list them, read the documents' state and export the active document as bytes.
//!
//! Requests come only from the parent window of the same origin; anything else is ignored.
//!
//! Request: `{pc: 1, id, method, params?, bytes?}` (`bytes` an `ArrayBuffer` or `Uint8Array`).
//! Reply:   `{pc: 1, id, ok: true, result, bytes?}` or `{pc: 1, id, ok: false, error: {code, message}}`;
//! reply bytes are an `ArrayBuffer`, transferred.
//! Event:   `{pc: 1, event: "ready", version}` once the app runs. A host that may have missed it
//! (its listener came after the frame started) asks `hello` until it gets an answer.
//!
//! Methods:
//! - `hello {}`: `{version}`; answers as soon as the app runs.
//! - `open {name?}` + bytes: open as a new document tab.
//! - `dispatch {command, params?}`: run an engine command on the active document (one undo step).
//! - `commands {}`: the command list (`command.list`: id, label, params doc, enabled…).
//! - `state {}`: the open documents (index, name, width, height, dirty, active).
//! - `export {format?: "png"|"jpeg"|"webp", quality?: 1..100}`: the active document, flattened.
//! - `markSaved {}`: the active document counts as saved (the host stored the export).
//!
//! A request that starts a background job (a large open, a long filter) is answered when the
//! job ends, with `{job, done: true}`.

use std::cell::RefCell;
use std::rc::Rc;

use photocraft_ui_egui::{HostOutcome, PhotocraftApp};
use serde_json::{Value, json};
use wasm_bindgen::JsCast as _;
use wasm_bindgen::JsValue;
use wasm_bindgen::closure::Closure;

const PROTOCOL: u32 = 1;
/// The most an `open` may carry; larger files are refused before they are decoded.
const MAX_OPEN_BYTES: usize = 256 * 1024 * 1024;

struct Request {
    id: f64,
    method: String,
    params: Value,
    bytes: Option<Vec<u8>>,
}

struct Failure {
    code: &'static str,
    message: String,
}

fn fail(code: &'static str, message: impl Into<String>) -> Failure {
    Failure { code, message: message.into() }
}

enum Answer {
    Value(Value),
    Bytes(Value, Vec<u8>),
    Job(u64),
}

type Queue = Rc<RefCell<Vec<Request>>>;

pub struct HostBridge {
    parent: web_sys::Window,
    origin: String,
    queue: Queue,
    /// Requests waiting for their background job: (request id, job).
    jobs: Vec<(f64, u64)>,
}

/// Whether the page was opened with `embed=1` in its query.
pub fn requested(query: &str) -> bool {
    query.trim_start_matches('?').split('&').any(|pair| pair == "embed=1")
}

impl HostBridge {
    /// Listen for the parent's messages and announce `ready`. `None` unless the page asked for
    /// embedding and really sits in a frame.
    pub fn install(query: &str, ctx: egui::Context) -> Option<Self> {
        if !requested(query) {
            return None;
        }
        let window = web_sys::window()?;
        let parent = window.parent().ok().flatten()?;
        if js_sys::Object::is(parent.as_ref(), window.as_ref()) {
            log::warn!("photocraft-web: embed=1 but the page is not in a frame; the host bridge is off");
            return None;
        }
        let origin = window.location().origin().ok()?;
        let queue = Queue::default();
        {
            let (queue, origin, parent) = (queue.clone(), origin.clone(), parent.clone());
            let cb = Closure::<dyn FnMut(web_sys::MessageEvent)>::new(move |e: web_sys::MessageEvent| {
                if e.origin() != origin {
                    return;
                }
                let from_parent = e.source().is_some_and(|source| js_sys::Object::is(source.as_ref(), parent.as_ref()));
                if !from_parent {
                    return;
                }
                if let Some(request) = parse(&e.data()) {
                    queue.borrow_mut().push(request);
                    ctx.request_repaint();
                }
            });
            window.add_event_listener_with_callback("message", cb.as_ref().unchecked_ref()).ok()?;
            cb.forget();
        }
        let bridge = Self { parent, origin, queue, jobs: Vec::new() };
        bridge.post(&json!({"pc": PROTOCOL, "event": "ready", "version": env!("CARGO_PKG_VERSION")}), None);
        Some(bridge)
    }

    /// Answer the requests that arrived since the last frame, and those whose job has ended.
    pub fn process(&mut self, app: &mut PhotocraftApp) {
        let requests = std::mem::take(&mut *self.queue.borrow_mut());
        for request in requests {
            let id = request.id;
            match handle(app, request) {
                Ok(Answer::Value(result)) => self.reply_ok(id, result, None),
                Ok(Answer::Bytes(result, bytes)) => self.reply_ok(id, result, Some(bytes)),
                Ok(Answer::Job(job)) => self.jobs.push((id, job)),
                Err(failure) => self.reply_err(id, &failure),
            }
        }
        let mut finished = Vec::new();
        self.jobs.retain(|&(id, job)| {
            let running = app.host_job_running(job);
            if !running {
                finished.push((id, job));
            }
            running
        });
        for (id, job) in finished {
            self.reply_ok(id, json!({"job": job, "done": true}), None);
        }
    }

    fn reply_ok(&self, id: f64, result: Value, bytes: Option<Vec<u8>>) {
        self.post(&json!({"pc": PROTOCOL, "id": id, "ok": true, "result": result}), bytes);
    }

    fn reply_err(&self, id: f64, failure: &Failure) {
        self.post(&json!({"pc": PROTOCOL, "id": id, "ok": false, "error": {"code": failure.code, "message": failure.message}}), None);
    }

    fn post(&self, message: &Value, bytes: Option<Vec<u8>>) {
        let Ok(object) = js_sys::JSON::parse(&message.to_string()) else {
            log::error!("photocraft-web: host bridge reply is not JSON");
            return;
        };
        let transfer = js_sys::Array::new();
        if let Some(bytes) = bytes {
            let buffer = js_sys::Uint8Array::from(bytes.as_slice()).buffer();
            if js_sys::Reflect::set(&object, &JsValue::from_str("bytes"), &buffer).is_err() {
                log::error!("photocraft-web: could not attach reply bytes");
                return;
            }
            transfer.push(&buffer);
        }
        if let Err(e) = self.parent.post_message_with_transfer(&object, &self.origin, &transfer) {
            log::error!("photocraft-web: host bridge post failed: {e:?}");
        }
    }
}

fn parse(data: &JsValue) -> Option<Request> {
    let get = |key: &str| js_sys::Reflect::get(data, &JsValue::from_str(key)).ok();
    if get("pc")?.as_f64()? != f64::from(PROTOCOL) {
        return None;
    }
    let id = get("id")?.as_f64()?;
    let method = get("method")?.as_string()?;
    let params = match get("params") {
        Some(p) if !p.is_undefined() && !p.is_null() => {
            let text = js_sys::JSON::stringify(&p).ok()?.as_string()?;
            serde_json::from_str(&text).ok()?
        }
        _ => json!({}),
    };
    let bytes = get("bytes").and_then(|b| {
        if let Some(buffer) = b.dyn_ref::<js_sys::ArrayBuffer>() {
            Some(js_sys::Uint8Array::new(buffer).to_vec())
        } else {
            b.dyn_ref::<js_sys::Uint8Array>().map(js_sys::Uint8Array::to_vec)
        }
    });
    Some(Request { id, method, params, bytes })
}

fn outcome(result: Result<HostOutcome, String>, code: &'static str) -> Result<Answer, Failure> {
    match result {
        Ok(HostOutcome::Done(value)) => Ok(Answer::Value(value)),
        Ok(HostOutcome::Job(job)) => Ok(Answer::Job(job)),
        Err(message) => Err(fail(code, message)),
    }
}

fn handle(app: &mut PhotocraftApp, request: Request) -> Result<Answer, Failure> {
    let p = &request.params;
    match request.method.as_str() {
        "open" => {
            let bytes = request.bytes.ok_or_else(|| fail("bad_request", "open needs `bytes`"))?;
            if bytes.is_empty() {
                return Err(fail("bad_request", "open got no bytes"));
            }
            if bytes.len() > MAX_OPEN_BYTES {
                return Err(fail("too_large", format!("the file is {} bytes; the most is {MAX_OPEN_BYTES}", bytes.len())));
            }
            let name = p.get("name").and_then(Value::as_str).filter(|n| !n.is_empty()).unwrap_or("image.png");
            outcome(app.host_open(name, &bytes), "open_failed")
        }
        "dispatch" => {
            let command = p.get("command").and_then(Value::as_str).ok_or_else(|| fail("bad_request", "dispatch needs `command`"))?;
            let params = p.get("params").cloned().unwrap_or_else(|| json!({}));
            outcome(app.host_execute(command, params), "command_failed")
        }
        "commands" => outcome(app.host_execute("command.list", json!({})), "command_failed"),
        "hello" => Ok(Answer::Value(json!({"version": env!("CARGO_PKG_VERSION")}))),
        "state" => Ok(Answer::Value(state(app))),
        "export" => export(app, p),
        "markSaved" => {
            let st = app.session.active_mut().ok_or_else(|| fail("no_document", "no open document"))?;
            st.saved_revision = st.revision;
            Ok(Answer::Value(json!({})))
        }
        other => Err(fail("unknown_method", format!("unknown method `{other}`"))),
    }
}

fn state(app: &PhotocraftApp) -> Value {
    let active = app.session.active_index();
    let documents: Vec<Value> = app
        .session
        .documents()
        .iter()
        .enumerate()
        .map(|(index, st)| {
            let doc = st.doc();
            json!({
                "index": index,
                "name": doc.name,
                "width": doc.size.width,
                "height": doc.size.height,
                "dirty": st.is_dirty(),
                "active": active == Some(index),
            })
        })
        .collect();
    json!({"documents": documents, "active": active})
}

fn export(app: &PhotocraftApp, p: &Value) -> Result<Answer, Failure> {
    let format = p.get("format").and_then(Value::as_str).unwrap_or("png");
    let (ext, mime) = match format {
        "png" => ("png", "image/png"),
        "jpeg" | "jpg" => ("jpg", "image/jpeg"),
        "webp" => ("webp", "image/webp"),
        other => return Err(fail("bad_request", format!("unsupported export format `{other}`; use png, jpeg or webp"))),
    };
    let mut opts = photocraft_io::ExportOptions::default();
    match p.get("quality") {
        None | Some(Value::Null) => {}
        Some(v) => {
            let q = v
                .as_u64()
                .filter(|q| (1..=100).contains(q))
                .and_then(|q| u8::try_from(q).ok())
                .ok_or_else(|| fail("bad_request", "`quality` must be a whole number from 1 to 100"))?;
            opts.encode.jpeg_quality = q;
            opts.encode.webp_quality = q;
            opts.encode.webp_lossless = false;
        }
    }
    let st = app.session.active().ok_or_else(|| fail("no_document", "no open document"))?;
    let doc = st.doc();
    let stem = std::path::Path::new(&doc.name).file_stem().map(|s| s.to_string_lossy().to_string()).filter(|s| !s.is_empty()).unwrap_or_else(|| "image".into());
    let name = format!("{stem}.{ext}");
    let exported = photocraft_io::export(doc, &name, &opts).map_err(|e| fail("export_failed", e.to_string()))?;
    Ok(Answer::Bytes(json!({"name": name, "mime": mime, "warnings": exported.warnings}), exported.bytes))
}

