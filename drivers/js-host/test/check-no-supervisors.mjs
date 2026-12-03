// Suite-level leak check, run after all test files: no supervisor of this
// checkout may still be running. Any that are found are reported, their
// process groups are killed (they run this checkout's exact supervisor path),
// and the check fails.
import {
	browserProcesses,
	killPids,
	killGroups,
	settle,
	supervisors,
} from "./processes.mjs";

const left = await settle(supervisors, 3000);
if (left.length > 0) {
	process.stderr.write(
		`js-host tests left ${left.length} supervisor(s) running: ${JSON.stringify(left)}\n`,
	);
	killGroups(left);
	process.exit(1);
}
// Browser processes of the pinned build the tests used (JS_HOST_TEST_BROWSER).
const browser = process.env.JS_HOST_TEST_BROWSER || "";
const browsers = await settle(() => browserProcesses(browser), 3000);
if (browsers.length > 0) {
	process.stderr.write(
		`js-host tests left ${browsers.length} browser process(es) running: ${JSON.stringify(browsers)}\n`,
	);
	killPids(browsers.map((b) => b.pid));
	process.exit(1);
}
// workerd processes of the pinned build the tests used (JS_HOST_TEST_WORKERD).
const workerd = process.env.JS_HOST_TEST_WORKERD || "";
const isolates = await settle(() => browserProcesses(workerd), 3000);
if (isolates.length > 0) {
	process.stderr.write(
		`js-host tests left ${isolates.length} workerd process(es) running: ${JSON.stringify(isolates)}\n`,
	);
	killPids(isolates.map((b) => b.pid));
	process.exit(1);
}
process.stdout.write(
	`[ok] no js-host supervisor${browser ? ", browser" : ""}${workerd ? ", workerd" : ""} process left running\n`,
);
