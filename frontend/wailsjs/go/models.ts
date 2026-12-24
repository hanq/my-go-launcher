export namespace main {
	
	export class GoModSubmodule {
	    path: string;
	    hasGoMod: boolean;
	    ignored: boolean;
	
	    static createFrom(source: any = {}) {
	        return new GoModSubmodule(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.path = source["path"];
	        this.hasGoMod = source["hasGoMod"];
	        this.ignored = source["ignored"];
	    }
	}
	export class GoModSkipState {
	    isGit: boolean;
	    hasGoMod: boolean;
	    ignored: boolean;
	    submodules: GoModSubmodule[];
	
	    static createFrom(source: any = {}) {
	        return new GoModSkipState(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.isGit = source["isGit"];
	        this.hasGoMod = source["hasGoMod"];
	        this.ignored = source["ignored"];
	        this.submodules = this.convertValues(source["submodules"], GoModSubmodule);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	
	export class LaunchCommand {
	    id: string;
	    workspaceId: string;
	    mainEntryId: string;
	    name: string;
	    moduleDir: string;
	    modulePath: string;
	    mainDir: string;
	    mainFile: string;
	    workDir?: string;
	    envVars: Record<string, string>;
	    runArgs: string[];
	    logLevelPattern?: string;
	    lastPid: number;
	    status: string;
	    pid: number;
	    mode: string;
	    exitCode: number;
	
	    static createFrom(source: any = {}) {
	        return new LaunchCommand(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.workspaceId = source["workspaceId"];
	        this.mainEntryId = source["mainEntryId"];
	        this.name = source["name"];
	        this.moduleDir = source["moduleDir"];
	        this.modulePath = source["modulePath"];
	        this.mainDir = source["mainDir"];
	        this.mainFile = source["mainFile"];
	        this.workDir = source["workDir"];
	        this.envVars = source["envVars"];
	        this.runArgs = source["runArgs"];
	        this.logLevelPattern = source["logLevelPattern"];
	        this.lastPid = source["lastPid"];
	        this.status = source["status"];
	        this.pid = source["pid"];
	        this.mode = source["mode"];
	        this.exitCode = source["exitCode"];
	    }
	}
	export class LogLine {
	    stream: string;
	    line: string;
	    seq: number;
	
	    static createFrom(source: any = {}) {
	        return new LogLine(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.stream = source["stream"];
	        this.line = source["line"];
	        this.seq = source["seq"];
	    }
	}
	export class MainEntry {
	    id: string;
	    workspaceId: string;
	    name: string;
	    moduleDir: string;
	    modulePath: string;
	    mainDir: string;
	    mainFile: string;
	
	    static createFrom(source: any = {}) {
	        return new MainEntry(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.workspaceId = source["workspaceId"];
	        this.name = source["name"];
	        this.moduleDir = source["moduleDir"];
	        this.modulePath = source["modulePath"];
	        this.mainDir = source["mainDir"];
	        this.mainFile = source["mainFile"];
	    }
	}
	export class OrchestrationNode {
	    commandId: string;
	    dependsOn?: string[];
	    stopBefore?: string[];
	    startWaitMs?: number;
	    stopTimeoutMs?: number;
	    continueOnError?: boolean;
	
	    static createFrom(source: any = {}) {
	        return new OrchestrationNode(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.commandId = source["commandId"];
	        this.dependsOn = source["dependsOn"];
	        this.stopBefore = source["stopBefore"];
	        this.startWaitMs = source["startWaitMs"];
	        this.stopTimeoutMs = source["stopTimeoutMs"];
	        this.continueOnError = source["continueOnError"];
	    }
	}
	export class Orchestration {
	    nodes: OrchestrationNode[];
	
	    static createFrom(source: any = {}) {
	        return new Orchestration(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.nodes = this.convertValues(source["nodes"], OrchestrationNode);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class OrchestrationStepResult {
	    commandId: string;
	    name: string;
	    status: string;
	    message?: string;
	    pid?: number;
	
	    static createFrom(source: any = {}) {
	        return new OrchestrationStepResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.commandId = source["commandId"];
	        this.name = source["name"];
	        this.status = source["status"];
	        this.message = source["message"];
	        this.pid = source["pid"];
	    }
	}
	export class OrchestrationEvent {
	    workspaceId: string;
	    action: string;
	    phase: string;
	    current?: string;
	    error?: string;
	    steps: OrchestrationStepResult[];
	
	    static createFrom(source: any = {}) {
	        return new OrchestrationEvent(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.workspaceId = source["workspaceId"];
	        this.action = source["action"];
	        this.phase = source["phase"];
	        this.current = source["current"];
	        this.error = source["error"];
	        this.steps = this.convertValues(source["steps"], OrchestrationStepResult);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	
	
	export class ProcessInfo {
	    pid: number;
	    executable: string;
	    commandLine: string;
	    reason: string;
	
	    static createFrom(source: any = {}) {
	        return new ProcessInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.pid = source["pid"];
	        this.executable = source["executable"];
	        this.commandLine = source["commandLine"];
	        this.reason = source["reason"];
	    }
	}
	export class ShellCompletion {
	    word: string;
	    candidates: string[];
	
	    static createFrom(source: any = {}) {
	        return new ShellCompletion(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.word = source["word"];
	        this.candidates = source["candidates"];
	    }
	}
	export class ShellSessionInfo {
	    id: string;
	    workspaceId: string;
	    commandId: string;
	    dir: string;
	    shell: string;
	    startedAt: number;
	    running: boolean;
	
	    static createFrom(source: any = {}) {
	        return new ShellSessionInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.workspaceId = source["workspaceId"];
	        this.commandId = source["commandId"];
	        this.dir = source["dir"];
	        this.shell = source["shell"];
	        this.startedAt = source["startedAt"];
	        this.running = source["running"];
	    }
	}
	export class legacyApp {
	    id: string;
	    workspaceId: string;
	    name: string;
	    moduleDir: string;
	    modulePath: string;
	    mainDir: string;
	    mainFile: string;
	    envVars: Record<string, string>;
	    runArgs: string[];
	    status: string;
	    pid: number;
	    mode: string;
	    exitCode: number;
	
	    static createFrom(source: any = {}) {
	        return new legacyApp(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.workspaceId = source["workspaceId"];
	        this.name = source["name"];
	        this.moduleDir = source["moduleDir"];
	        this.modulePath = source["modulePath"];
	        this.mainDir = source["mainDir"];
	        this.mainFile = source["mainFile"];
	        this.envVars = source["envVars"];
	        this.runArgs = source["runArgs"];
	        this.status = source["status"];
	        this.pid = source["pid"];
	        this.mode = source["mode"];
	        this.exitCode = source["exitCode"];
	    }
	}
	export class Workspace {
	    id: string;
	    name: string;
	    rootPath: string;
	    envVars: Record<string, string>;
	    logLevelPattern?: string;
	    createdAt: number;
	    mainEntries: MainEntry[];
	    commands: LaunchCommand[];
	    orchestration?: Orchestration;
	    shellHistory?: string[];
	    shellFavorites?: string[];
	    apps?: legacyApp[];
	
	    static createFrom(source: any = {}) {
	        return new Workspace(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	        this.rootPath = source["rootPath"];
	        this.envVars = source["envVars"];
	        this.logLevelPattern = source["logLevelPattern"];
	        this.createdAt = source["createdAt"];
	        this.mainEntries = this.convertValues(source["mainEntries"], MainEntry);
	        this.commands = this.convertValues(source["commands"], LaunchCommand);
	        this.orchestration = this.convertValues(source["orchestration"], Orchestration);
	        this.shellHistory = source["shellHistory"];
	        this.shellFavorites = source["shellFavorites"];
	        this.apps = this.convertValues(source["apps"], legacyApp);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}

}

