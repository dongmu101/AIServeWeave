//! AIServeWeave fork: entry points for a page that embeds the web app (`photocraft-web`'s host
//! bridge). They run commands the way the control channel's `engine.execute` does
//! (`control::dispatch`), which is desktop-only, so the browser build gets the same behaviour
//! without the TCP channel.

use photocraft_engine::jobs::JobId;

use super::{PhotocraftApp, Value};

/// What a host request started.
#[derive(Debug)]
pub enum HostOutcome {
    /// Finished now, with the command's reply.
    Done(Value),
    /// Runs as a background job; [`PhotocraftApp::host_job_running`] says when it has ended.
    Job(u64),
}

impl PhotocraftApp {
    /// Run engine command `id` programmatically, as the control channel's `engine.execute`
    /// does: never through a dialog, refused while a modal dialog is open.
    /// Only engine commands are accepted (not UI-only menu ids).
    pub fn host_execute(&mut self, id: &str, params: Value) -> Result<HostOutcome, String> {
        if photocraft_engine::commands::find(id).is_none() {
            return Err(format!("unknown engine command `{id}`"));
        }
        if !crate::menus::allows(self, &craft::keymap::CommandRef::new(id)) {
            return Err("command is unavailable while a modal dialog is open".into());
        }
        self.host_run(|app| {
            if id != photocraft_engine::artboard_cmds::SHOW_NAMES_COMMAND {
                crate::type_box_preview::end_drag(app);
            }
            let previous = std::mem::replace(&mut app.programmatic_playback, true);
            let result = app.run(id, params);
            app.programmatic_playback = previous;
            result
        })
    }

    /// Open `bytes` as a new document named `name` (large files open as a background job).
    pub fn host_open(&mut self, name: &str, bytes: &[u8]) -> Result<HostOutcome, String> {
        self.host_run(|app| app.open_bytes(name, bytes).map(|warnings| serde_json::json!({ "warnings": warnings })))
    }

    /// Whether background job `job` (from [`HostOutcome::Job`]) is still running.
    pub fn host_job_running(&self, job: u64) -> bool {
        self.session.job(JobId(job)).is_some()
    }

    // Unlike the control channel this leaves script events alone: toggling the preference
    // re-applies every preference (`Session::apply_prefs`), which reads the clock and traps in
    // the browser ("time not implemented on this platform").
    fn host_run(&mut self, run: impl FnOnce(&mut Self) -> Result<Value, String>) -> Result<HostOutcome, String> {
        self.jobs.last_started = None;
        let value = run(self)?;
        Ok(match self.jobs.last_started.take() {
            Some(job) => HostOutcome::Job(job.0),
            None => HostOutcome::Done(value),
        })
    }
}
