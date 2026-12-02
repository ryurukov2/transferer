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

