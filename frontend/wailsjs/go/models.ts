export namespace core {
	
	export class HistoryEntry {
	    time: number;
	    direction: string;
	    kind: string;
	    name: string;
	    peer: string;
	    size: number;
	    result: string;
	    error?: string;
	    local?: string;
	
	    static createFrom(source: any = {}) {
	        return new HistoryEntry(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.time = source["time"];
	        this.direction = source["direction"];
	        this.kind = source["kind"];
	        this.name = source["name"];
	        this.peer = source["peer"];
	        this.size = source["size"];
	        this.result = source["result"];
	        this.error = source["error"];
	        this.local = source["local"];
	    }
	}

}

export namespace main {
	
	export class fileData {
	    name: string;
	    isFolder: boolean;
	    size: number;
	
	    static createFrom(source: any = {}) {
	        return new fileData(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.isFolder = source["isFolder"];
	        this.size = source["size"];
	    }
	}
	export class folderResult {
	    path: string;
	    files: number;
	    skipped: number;
	
	    static createFrom(source: any = {}) {
	        return new folderResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.path = source["path"];
	        this.files = source["files"];
	        this.skipped = source["skipped"];
	    }
	}

}

