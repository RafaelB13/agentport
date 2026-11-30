export declare const MAX_LINES: number

export declare function followStart(lines: readonly string[], boundary: number | undefined): { pending: string[] }

export declare function dropRepeated(
  pending: readonly string[],
  incoming: readonly string[],
): { lines: string[]; pending: string[] }

export declare function appendCapped(buffer: readonly string[], lines: readonly string[], max?: number): string[]

export declare function splitStamp(line: string): [string, string]

export declare function logFileName(name: string, port: number, date: Date): string
