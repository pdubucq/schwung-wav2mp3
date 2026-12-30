/*
 * WAV to MP3 - Move tool UI.
 *
 * QuickJS tool: browse /data/UserData/UserLibrary for WAV files, ask the mp3d
 * service on 127.0.0.1:18471 to encode one, show progress read from the
 * service's state.json, then report the result.
 *
 * Controls:
 *   Jog wheel   scroll
 *   Jog click   open folder / convert / confirm / dismiss
 *   Back        up one folder; at UserLibrary, leave the tool
 */

import * as os from 'os';

import {
    MidiCC,
    MoveMainKnob, MoveMainButton, MoveBack
} from '/data/UserData/schwung/shared/constants.mjs';

import { decodeDelta } from '/data/UserData/schwung/shared/input_filter.mjs';
import { drawMenuList } from '/data/UserData/schwung/shared/menu_layout.mjs';
import { announce } from '/data/UserData/schwung/shared/screen_reader.mjs';

/* ============ Constants ============ */

var SCREEN_W = 128;
var SCREEN_H = 64;
var MAX_VISIBLE = 4;
var POLL_EVERY_TICKS = 6;

var START_DIR = "/data/UserData/UserLibrary";
var OUTPUT_DIR = "/data/UserData/UserLibrary/mp3";
var MODULE_DIR = "/data/UserData/schwung/modules/tools/wav2mp3";
var STATE_PATH = MODULE_DIR + "/state.json";
var WORK_DIR = "/data/UserData/schwung";
var REQ_PATH = WORK_DIR + "/wav2mp3_req.json";
var RESP_PATH = WORK_DIR + "/wav2mp3_resp.json";
var CURL_STATUS_PATH = WORK_DIR + "/wav2mp3_curl_status.json";
var SERVICE_URL = "http://127.0.0.1:18471";
var ENCODE_URL = SERVICE_URL + "/encode";
var MANAGER_RESTART_URL = "http://127.0.0.1:7700/api/services/wav2mp3/restart";
var PROBE_RESP_PATH = WORK_DIR + "/wav2mp3_probe_resp.json";
var PROBE_STATUS_PATH = WORK_DIR + "/wav2mp3_probe_status.json";
var MGR_RESP_PATH = WORK_DIR + "/wav2mp3_mgr_resp.json";
var MGR_STATUS_PATH = WORK_DIR + "/wav2mp3_mgr_status.json";

var FLOW_NONE = 0;
var FLOW_PROBE = 1;
var FLOW_RESTART = 2;
var FLOW_WAIT_RETRY = 3;

var VIEW_BROWSER = 1;
var VIEW_CONFIRM = 2;
var VIEW_CONVERTING = 3;
var VIEW_RESULT = 4;
var VIEW_SERVICE_OFF = 5;

/* ============ State ============ */

var currentView = VIEW_BROWSER;
var currentDir = START_DIR;
var items = [];
var selectedIndex = 0;

var pendingPath = "";
var pendingOutput = "";

var convertPath = "";
var convertOutput = "";
var converting = false;
var sawCurlStatus = false;
var pct = 0;
var waitSinceMs = 0;

var flow = FLOW_NONE;
var flowRestarted = false;
var flowDeadline = 0;
var flowProbeDeadline = 0;
var flowRetryAt = 0;
var convertPendingPath = "";
var postInFlight = false;
var startingService = false;
var warmupPending = false;

var resultOk = false;
var resultLines = [];

var tickCount = 0;

/* ============ Small helpers ============ */

function basename(path) {
    var p = String(path || "");
    var idx = p.lastIndexOf("/");
    return idx >= 0 ? p.slice(idx + 1) : p;
}

function dirname(path) {
    var p = String(path || "");
    var idx = p.lastIndexOf("/");
    if (idx <= 0) return "/";
    return p.slice(0, idx);
}

function truncLabel(str, max) {
    if (!max) max = 21;
    str = String(str || "");
    if (str.length > max) return str.slice(0, max - 3) + "...";
    return str;
}

function mp3PathFor(wavPath) {
    var name = basename(wavPath).replace(/\.wav$/i, ".mp3");
    return OUTPUT_DIR + "/" + name;
}

function clampPct(p) {
    p = parseInt(p, 10);
    if (isNaN(p)) return 0;
    if (p < 0) return 0;
    if (p > 100) return 100;
    return p;
}

function wrapText(text, width) {
    var out = [];
    var words = String(text || "").split(/\s+/);
    var cur = "";
    for (var i = 0; i < words.length; i++) {
        var w = words[i];
        if (!w) continue;
        while (w.length > width) {
            if (cur) { out.push(cur); cur = ""; }
            out.push(w.slice(0, width));
            w = w.slice(width);
        }
        if (!cur) cur = w;
        else if (cur.length + 1 + w.length <= width) cur += " " + w;
        else { out.push(cur); cur = w; }
    }
    if (cur) out.push(cur);
    return out;
}

function readJsonFile(path) {
    try {
        if (typeof host_read_file !== "function") return null;
        var raw = host_read_file(path);
        if (!raw) return null;
        var obj = JSON.parse(raw);
        return (obj && typeof obj === "object") ? obj : null;
    } catch (e) {
        return null;
    }
}

function writeJsonFile(path, obj) {
    try {
        if (typeof host_write_file !== "function") return false;
        return !!host_write_file(path, JSON.stringify(obj));
    } catch (e) {
        return false;
    }
}

function removeFile(path) {
    try { os.remove(path); } catch (e) {}
}

function getState() {
    return readJsonFile(STATE_PATH);
}

/* ============ Filesystem ============ */

function readdirNames(path) {
    try {
        var out = os.readdir(path);
        if (!out) return [];
        if (Array.isArray(out) && Array.isArray(out[0])) return out[0];
        if (Array.isArray(out)) return out;
        return [];
    } catch (e) {
        return [];
    }
}

function statOf(path) {
    try {
        var st = os.stat(path);
        if (!st) return null;
        var obj = Array.isArray(st) ? st[0] : st;
        return (obj && typeof obj === "object") ? obj : null;
    } catch (e) {
        return null;
    }
}

function isDirStat(st) {
    return !!(st && typeof st.mode === "number" &&
        (st.mode & 0o170000) === 0o040000);
}

function compareName(a, b) {
    var al = a.name.toLowerCase();
    var bl = b.name.toLowerCase();
    if (al < bl) return -1;
    if (al > bl) return 1;
    if (a.name < b.name) return -1;
    if (a.name > b.name) return 1;
    return 0;
}

/* Folders first, then .wav files, each group sorted. */
function listDir(path) {
    var names = readdirNames(path);
    var dirs = [];
    var wavs = [];
    var base = String(path || "").replace(/\/+$/, "");

    for (var i = 0; i < names.length; i++) {
        var name = names[i];
        if (!name || name === "." || name === "..") continue;
        var full = base + "/" + name;
        var st = statOf(full);
        if (!st) continue;
        if (isDirStat(st)) {
            dirs.push({ name: name, path: full, kind: "dir", label: name + "/" });
        } else if (/\.wav$/i.test(name)) {
            wavs.push({ name: name, path: full, kind: "wav", label: name });
        }
    }

    dirs.sort(compareName);
    wavs.sort(compareName);
    return dirs.concat(wavs);
}

function openDir(path) {
    currentDir = path;
    items = listDir(path);
    selectedIndex = 0;
    announce(basename(path) + ", " + (items.length ? items[0].label : "empty"));
}

/* ============ Conversion flow ============ */

function removeWorkFiles() {
    removeFile(CURL_STATUS_PATH);
    removeFile(RESP_PATH);
    removeFile(PROBE_STATUS_PATH);
    removeFile(PROBE_RESP_PATH);
    removeFile(MGR_STATUS_PATH);
    removeFile(MGR_RESP_PATH);
}

function showServiceOff() {
    converting = false;
    postInFlight = false;
    startingService = false;
    convertPendingPath = "";
    currentView = VIEW_SERVICE_OFF;
    announce("MP3 service off. Enable it on the module page.");
}

function showResult(ok, errMsg) {
    converting = false;
    postInFlight = false;
    startingService = false;
    convertPendingPath = "";
    resultOk = ok;
    resultLines = [];
    if (ok) {
        resultLines.push(truncLabel(basename(convertOutput), 20));
        resultLines.push("in " + truncLabel(basename(dirname(convertOutput)) || "/", 17));
    } else {
        var lines = wrapText(errMsg || "Encoding failed", 20);
        for (var i = 0; i < lines.length && i < 3; i++) resultLines.push(lines[i]);
    }
    currentView = VIEW_RESULT;
    announce(ok ? ("Saved " + basename(convertOutput))
                : ("Failed: " + (errMsg || "encoding failed")));
}

function adoptJob(st) {
    convertPath = st.input || "";
    convertOutput = st.output || (st.input ? mp3PathFor(st.input) : "");
    converting = true;
    postInFlight = false;
    startingService = false;
    convertPendingPath = "";
    sawCurlStatus = true;
    waitSinceMs = 0;
    pct = clampPct(st.pct);
    currentView = VIEW_CONVERTING;
    announce("Converting " + basename(convertPath));
}

function launchProbe() {
    removeFile(PROBE_STATUS_PATH);
    removeFile(PROBE_RESP_PATH);
    if (typeof host_http_request_background !== "function") {
        serviceFailed();
        return;
    }
    var ok = false;
    try {
        ok = host_http_request_background({
            url: SERVICE_URL + "/status",
            method: "GET",
            response_path: PROBE_RESP_PATH,
            status_path: PROBE_STATUS_PATH,
            timeout_seconds: 2
        });
    } catch (e) {
        ok = false;
    }
    if (!ok) {
        serviceFailed();
        return;
    }
    flow = FLOW_PROBE;
    flowProbeDeadline = Date.now() + 3000;
}

function startManagerRestart() {
    removeFile(MGR_STATUS_PATH);
    removeFile(MGR_RESP_PATH);
    if (typeof host_http_request_background !== "function") {
        serviceFailed();
        return;
    }
    var ok = false;
    try {
        ok = host_http_request_background({
            url: MANAGER_RESTART_URL,
            method: "POST",
            response_path: MGR_RESP_PATH,
            status_path: MGR_STATUS_PATH,
            timeout_seconds: 5
        });
    } catch (e) {
        ok = false;
    }
    if (!ok) {
        serviceFailed();
        return;
    }
    flow = FLOW_RESTART;
    flowDeadline = Date.now() + 8000;
}

function beginEnsureService() {
    if (flow !== FLOW_NONE) return;
    flowRestarted = false;
    launchProbe();
}

function serviceReady() {
    flow = FLOW_NONE;
    if (convertPendingPath) {
        var path = convertPendingPath;
        convertPendingPath = "";
        doPostEncode(path);
    }
}

function serviceFailed() {
    flow = FLOW_NONE;
    if (convertPendingPath) showServiceOff();
}

function pollFlow() {
    var now = Date.now();

    if (flow === FLOW_PROBE) {
        var ps = readJsonFile(PROBE_STATUS_PATH);
        if (!ps) {
            if (now > flowProbeDeadline) {
                if (!flowRestarted) startManagerRestart();
                else serviceFailed();
            }
            return;
        }
        if (ps.curl_exit === 0 && ps.http_status === 200) {
            removeFile(PROBE_STATUS_PATH);
            serviceReady();
            return;
        }
        if (!flowRestarted) {
            startManagerRestart();
            return;
        }
        if (now >= flowDeadline) {
            serviceFailed();
            return;
        }
        flow = FLOW_WAIT_RETRY;
        flowRetryAt = now + 250;
        return;
    }

    if (flow === FLOW_RESTART) {
        var ms = readJsonFile(MGR_STATUS_PATH);
        if (!ms) {
            if (now > flowDeadline) serviceFailed();
            return;
        }
        if (ms.curl_exit === 0 && ms.http_status === 200) {
            flowRestarted = true;
            flowDeadline = now + 6000;
            flow = FLOW_NONE;
            launchProbe();
            return;
        }
        serviceFailed();
        return;
    }

    if (flow === FLOW_WAIT_RETRY) {
        if (now < flowRetryAt) return;
        if (now >= flowDeadline) {
            serviceFailed();
            return;
        }
        launchProbe();
        return;
    }
}

function doPostEncode(wavPath) {
    startingService = false;
    convertPath = wavPath;
    convertOutput = mp3PathFor(wavPath);

    removeFile(CURL_STATUS_PATH);
    removeFile(RESP_PATH);

    if (!writeJsonFile(REQ_PATH, { path: wavPath })) {
        showServiceOff();
        return;
    }

    var ok = false;
    try {
        ok = host_http_request_background({
            url: ENCODE_URL,
            method: "POST",
            headers: ["Content-Type: application/json"],
            body_path: REQ_PATH,
            response_path: RESP_PATH,
            status_path: CURL_STATUS_PATH,
            timeout_seconds: 10
        });
    } catch (e) {
        ok = false;
    }
    if (!ok) {
        showServiceOff();
        return;
    }

    postInFlight = true;
    converting = true;
    sawCurlStatus = false;
    pct = 0;
    waitSinceMs = Date.now();
    currentView = VIEW_CONVERTING;
    announce("Converting " + basename(wavPath));
}

function startConvertFlow(wavPath) {
    pendingPath = wavPath;
    pendingOutput = mp3PathFor(wavPath);
    convertPath = wavPath;
    convertOutput = pendingOutput;
    convertPendingPath = wavPath;
    converting = true;
    startingService = true;
    postInFlight = false;
    sawCurlStatus = false;
    pct = 0;
    currentView = VIEW_CONVERTING;

    if (flow === FLOW_NONE) {
        flowRestarted = false;
        launchProbe();
    }
    announce("Converting " + basename(wavPath));
}

function pollEncode() {
    if (!converting || startingService || flow !== FLOW_NONE) return;
    var now = Date.now();

    if (!sawCurlStatus) {
        var cs = readJsonFile(CURL_STATUS_PATH);
        if (!cs) {
            if (now - waitSinceMs > 12000) showServiceOff();
            return;
        }
        sawCurlStatus = true;
        postInFlight = false;
        if (cs.curl_exit !== 0) {
            showServiceOff();
            return;
        }
        if (cs.http_status !== 200) {
            var body = readJsonFile(RESP_PATH);
            var msg = (body && body.error) ? body.error : ("HTTP " + cs.http_status);
            if (cs.http_status === 409) msg = "Another job is running";
            showResult(false, msg);
            return;
        }
        waitSinceMs = now;
    }

    var st = getState();
    if (!st || (st.input && st.input !== convertPath)) {
        if (waitSinceMs === 0) waitSinceMs = now;
        if (now - waitSinceMs > 3000) showServiceOff();
        return;
    }
    waitSinceMs = 0;

    if (st.state === "encoding") {
        pct = clampPct(st.pct);
        return;
    }
    if (st.state === "done") {
        if (st.output) convertOutput = st.output;
        pct = 100;
        showResult(true, "");
        return;
    }
    if (st.state === "error") {
        showResult(false, st.error || "Encoding failed");
        return;
    }
    showServiceOff();
}

function selectWav(item) {
    var st = getState();
    if (st && st.state === "encoding") {
        adoptJob(st);
        return;
    }

    pendingPath = item.path;
    pendingOutput = mp3PathFor(item.path);

    if (statOf(pendingOutput)) {
        currentView = VIEW_CONFIRM;
        announce("Overwrite " + basename(pendingOutput) + "? Click yes, back cancel.");
    } else {
        startConvertFlow(pendingPath);
    }
}

/* ============ Drawing ============ */

function drawHeader(title) {
    print(2, 2, truncLabel(title, 18), 1);
    fill_rect(0, 12, SCREEN_W, 1, 1);
}

function drawFooter(hints) {
    fill_rect(0, 55, SCREEN_W, 1, 1);
    if (!hints) return;
    var list = Array.isArray(hints) ? hints : [hints];
    if (list.length && list[0]) print(2, 57, list[0], 1);
    if (list.length > 1 && list[list.length - 1]) {
        var last = list[list.length - 1];
        var w = text_width(last);
        print(SCREEN_W - w - 2, 57, last, 1);
    }
}

function drawList(list, selIdx, topY) {
    drawMenuList({
        items: list,
        selectedIndex: selIdx,
        topY: topY,
        maxVisible: MAX_VISIBLE,
        keepOffLastRow: false,
        announce: false,
        getLabel: function(item) {
            return (item && item.label) ? item.label : "";
        }
    });
}

function drawBrowser() {
    clear_screen();
    drawHeader(basename(currentDir) || "UserLibrary");

    if (items.length === 0) {
        print(4, 26, "(empty folder)", 1);
        drawFooter(currentDir === START_DIR ? "Back: Exit" : "Back: Up");
        return;
    }

    drawList(items, selectedIndex, 15);
    drawFooter(currentDir === START_DIR ? "Back: Exit" : "Back: Up");
}

function drawConfirm() {
    clear_screen();
    drawHeader("Overwrite?");
    print(4, 18, truncLabel(basename(pendingOutput), 20), 1);
    print(4, 30, "exists in mp3/", 1);
    drawFooter(["Back: Cancel", "Click: Yes"]);
}

function drawConverting() {
    clear_screen();
    drawHeader("Converting");
    print(4, 18, truncLabel(basename(convertPath), 20), 1);

    if (startingService) {
        print(4, 29, "Starting service...", 1);
        drawFooter("");
        return;
    }

    print(4, 29, "Converting... " + pct + "%", 1);

    fill_rect(4, 40, 120, 7, 1);
    fill_rect(5, 41, 118, 5, 0);
    var w = Math.floor((pct / 100) * 118);
    if (w > 0) fill_rect(5, 41, w, 5, 1);

    drawFooter("");
}

function drawResult() {
    clear_screen();
    drawHeader(resultOk ? "Saved" : "Failed");
    for (var i = 0; i < resultLines.length && i < 3; i++) {
        print(4, 18 + i * 11, resultLines[i], 1);
    }
    drawFooter("Click: Back");
}

function drawServiceOff() {
    clear_screen();
    drawHeader("MP3 service off");
    print(4, 20, "Enable it on the", 1);
    print(4, 32, "module page", 1);
    drawFooter("Back");
}

/* ============ Input ============ */

function handleJog(delta) {
    if (currentView !== VIEW_BROWSER || items.length === 0) return;
    selectedIndex += delta;
    if (selectedIndex < 0) selectedIndex = 0;
    if (selectedIndex > items.length - 1) selectedIndex = items.length - 1;
    var it = items[selectedIndex];
    if (it) announce(it.label);
}

function handleClick() {
    switch (currentView) {
        case VIEW_BROWSER: {
            var it = items[selectedIndex];
            if (!it) break;
            if (it.kind === "dir") openDir(it.path);
            else selectWav(it);
            break;
        }
        case VIEW_CONFIRM:
            startConvertFlow(pendingPath);
            break;
        case VIEW_CONVERTING:
            break;
        case VIEW_RESULT:
        case VIEW_SERVICE_OFF:
            currentView = VIEW_BROWSER;
            announce(basename(currentDir));
            break;
    }
}

function handleBack() {
    switch (currentView) {
        case VIEW_BROWSER:
            if (currentDir === START_DIR) {
                if (typeof host_exit_module === "function") host_exit_module();
            } else {
                openDir(dirname(currentDir));
            }
            break;
        case VIEW_CONFIRM:
            currentView = VIEW_BROWSER;
            announce("Cancelled");
            break;
        case VIEW_CONVERTING:
            break;
        case VIEW_RESULT:
        case VIEW_SERVICE_OFF:
            currentView = VIEW_BROWSER;
            announce(basename(currentDir));
            break;
    }
}

/* ============ Entry points ============ */

globalThis.init = function() {
    currentView = VIEW_BROWSER;
    currentDir = START_DIR;
    selectedIndex = 0;
    converting = false;
    postInFlight = false;
    startingService = false;
    sawCurlStatus = false;
    convertPendingPath = "";
    flow = FLOW_NONE;
    flowRestarted = false;
    warmupPending = true;
    resultLines = [];
    resultOk = false;
    pct = 0;
    waitSinceMs = 0;
    tickCount = 0;
    items = listDir(START_DIR);
    removeWorkFiles();
    announce("WAV to MP3, " + (items.length ? items[0].label : "empty"));
};

globalThis.tick = function() {
    tickCount++;

    if (warmupPending && tickCount >= 1) {
        warmupPending = false;
        if (flow === FLOW_NONE && !converting) beginEnsureService();
    }

    if ((tickCount % POLL_EVERY_TICKS) === 0) {
        if (flow !== FLOW_NONE) pollFlow();
        if (currentView === VIEW_CONVERTING && converting) pollEncode();
    }

    switch (currentView) {
        case VIEW_BROWSER: drawBrowser(); break;
        case VIEW_CONFIRM: drawConfirm(); break;
        case VIEW_CONVERTING: drawConverting(); break;
        case VIEW_RESULT: drawResult(); break;
        case VIEW_SERVICE_OFF: drawServiceOff(); break;
        default: drawBrowser(); break;
    }
};

globalThis.onMidiMessageInternal = function(data) {
    var status = data[0] & 0xF0;
    if (status !== MidiCC) return;

    var cc = data[1];
    var val = data[2];

    if (cc === MoveMainKnob && val > 0) {
        handleJog(decodeDelta(val));
        return;
    }
    if (cc === MoveMainButton && val > 0) {
        handleClick();
        return;
    }
    if (cc === MoveBack && val > 0) {
        handleBack();
        return;
    }
};
