//! The C interface for a device's app. `include/pixelbrite_link.h` describes it.

use std::{
    ffi::{CStr, CString, c_char, c_void},
    sync::OnceLock,
};

use anyhow::{Context as _, Result, ensure};
use tokio::{runtime::Runtime, task::JoinHandle};

use crate::{Device, DeviceEvent, Events};

pub type OnEvent = unsafe extern "C" fn(event: *const c_char, context: *mut c_void);

pub struct Running {
    runtime: &'static Runtime,
    device: Device,
    events: JoinHandle<()>,
}

struct Context(*mut c_void);
// The caller keeps the context valid for serial use by worker threads through stop.
unsafe impl Send for Context {}

fn runtime() -> Result<&'static Runtime> {
    static RUNTIME: OnceLock<std::io::Result<Runtime>> = OnceLock::new();
    RUNTIME
        .get_or_init(|| tokio::runtime::Builder::new_multi_thread().worker_threads(2).enable_all().build())
        .as_ref()
        .map_err(|_| anyhow::anyhow!("the system refused a worker thread"))
}

fn text(value: impl Into<Vec<u8>>) -> *mut c_char {
    CString::new(value).unwrap_or_default().into_raw()
}

unsafe fn input<'a>(ptr: *const c_char) -> Result<&'a str> {
    ensure!(!ptr.is_null(), "missing string");
    Ok(unsafe { CStr::from_ptr(ptr) }.to_str()?)
}

/// Returns `f`'s value, or null with the reason in `error`.
unsafe fn or_error<T>(error: *mut *mut c_char, f: impl FnOnce() -> Result<*mut T>) -> *mut T {
    if !error.is_null() {
        unsafe { *error = std::ptr::null_mut() };
    }
    f().unwrap_or_else(|reason| {
        if !error.is_null() {
            unsafe { *error = text(format!("{reason:#}")) };
        }
        std::ptr::null_mut()
    })
}

#[unsafe(no_mangle)]
pub unsafe extern "C" fn pixelbrite_link_join(
    invitation: *const c_char,
    name: *const c_char,
    error: *mut *mut c_char,
) -> *mut c_char {
    unsafe {
        or_error(error, || {
            let (invitation, name) = (input(invitation)?, input(name)?);
            let joined = runtime()?.block_on(crate::join(invitation, name))?;
            Ok(text(serde_json::to_vec(&joined)?))
        })
    }
}

#[unsafe(no_mangle)]
pub unsafe extern "C" fn pixelbrite_link_start(
    link: *const c_char,
    on_event: Option<OnEvent>,
    context: *mut c_void,
    error: *mut *mut c_char,
) -> *mut Running {
    let context = Context(context);
    unsafe {
        or_error(error, || {
            let on_event = on_event.context("missing event callback")?;
            let link = serde_json::from_str(input(link)?).map_err(|_| anyhow::anyhow!("invalid link"))?;
            let (events, mut heard) = Events::<DeviceEvent>::channel(256);
            let runtime = runtime()?;
            let device = runtime.block_on(Device::start(link, events))?;
            let events = runtime.spawn(async move {
                let context = context;
                while let Some(event) = heard.recv().await {
                    if let Ok(event) = CString::new(serde_json::to_vec(&event).unwrap_or_default()) {
                        // The app may call a blocking entry point for a different link.
                        tokio::task::block_in_place(|| on_event(event.as_ptr(), context.0));
                    }
                }
                // A stalled reader lost events. Tell the app to discard the handle.
                tokio::task::block_in_place(|| on_event(c"{\"type\":\"events_lost\"}".as_ptr(), context.0));
            });
            Ok(Box::into_raw(Box::new(Running { runtime, device, events })))
        })
    }
}

#[unsafe(no_mangle)]
pub unsafe extern "C" fn pixelbrite_link_pause(running: *const Running) {
    if let Some(running) = unsafe { running.as_ref() } {
        running.device.pause();
    }
}

#[unsafe(no_mangle)]
pub unsafe extern "C" fn pixelbrite_link_resume(running: *const Running) {
    if let Some(running) = unsafe { running.as_ref() } {
        let _entered = running.runtime.enter();
        running.device.resume();
    }
}

#[unsafe(no_mangle)]
pub unsafe extern "C" fn pixelbrite_link_update(running: *const Running, pass: *const c_char) {
    if let Some(running) = unsafe { running.as_ref() }
        && let Ok(pass) = unsafe { input(pass) }
    {
        let _entered = running.runtime.enter();
        let _ = running.device.update(pass);
    }
}

#[unsafe(no_mangle)]
pub unsafe extern "C" fn pixelbrite_link_stop(running: *mut Running) {
    if running.is_null() {
        return;
    }
    let Running { runtime, device, events } = *unsafe { Box::from_raw(running) };
    runtime.block_on(async {
        events.abort();
        device.close().await;
        // The app frees its context once this returns.
        let _ = events.await;
    });
}

#[unsafe(no_mangle)]
pub unsafe extern "C" fn pixelbrite_link_string_free(value: *mut c_char) {
    if !value.is_null() {
        drop(unsafe { CString::from_raw(value) });
    }
}
