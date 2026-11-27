// Standard Schema (docs/generation.md, Standard Schema): a validator for
// each object, over checkObject, with the ~standard interface any Standard
// Schema consumer takes. Imported by index.ts alone (no other runtime file
// imports it).
//
// StandardTypedV1 and StandardSchemaV1 below are copied from the Standard
// Schema spec (https://standardschema.dev; the @standard-schema/spec
// package's src/index.ts, MIT licensed), as the spec asks of a library
// that implements it, unchanged but for formatting.

import type { Evaluator, PathSegment } from "./object.ts";

/** The Standard Typed interface. This is a base type extended by other specs. */
export interface StandardTypedV1<Input = unknown, Output = Input> {
  /** The Standard properties. */
  readonly "~standard": StandardTypedV1.Props<Input, Output>;
}

export declare namespace StandardTypedV1 {
  /** The Standard Typed properties interface. */
  export interface Props<Input = unknown, Output = Input> {
    /** The version number of the standard. */
    readonly version: 1;
    /** The vendor name of the schema library. */
    readonly vendor: string;
    /** Inferred types associated with the schema. */
    readonly types?: Types<Input, Output> | undefined;
  }

  /** The Standard Typed types interface. */
  export interface Types<Input = unknown, Output = Input> {
    /** The input type of the schema. */
    readonly input: Input;
    /** The output type of the schema. */
    readonly output: Output;
  }

  /** Infers the input type of a Standard Typed. */
  export type InferInput<Schema extends StandardTypedV1> = NonNullable<Schema["~standard"]["types"]>["input"];

  /** Infers the output type of a Standard Typed. */
  export type InferOutput<Schema extends StandardTypedV1> = NonNullable<Schema["~standard"]["types"]>["output"];
}

/** The Standard Schema interface. */
export interface StandardSchemaV1<Input = unknown, Output = Input> {
  /** The Standard Schema properties. */
  readonly "~standard": StandardSchemaV1.Props<Input, Output>;
}

export declare namespace StandardSchemaV1 {
  /** The Standard Schema properties interface. */
  export interface Props<Input = unknown, Output = Input> extends StandardTypedV1.Props<Input, Output> {
    /** Validates unknown input values. */
    readonly validate: (value: unknown, options?: StandardSchemaV1.Options | undefined) => Result<Output> | Promise<Result<Output>>;
  }

  /** The result interface of the validate function. */
  export type Result<Output> = SuccessResult<Output> | FailureResult;

  /** The result interface if validation succeeds. */
  export interface SuccessResult<Output> {
    /** The typed output value. */
    readonly value: Output;
    /** A falsy value for `issues` indicates success. */
    readonly issues?: undefined;
  }

  export interface Options {
    /** Explicit support for additional vendor-specific parameters, if needed. */
    readonly libraryOptions?: Record<string, unknown> | undefined;
  }

  /** The result interface if validation fails. */
  export interface FailureResult {
    /** The issues of failed validation. */
    readonly issues: ReadonlyArray<Issue>;
  }

  /** The issue interface of the failure output. */
  export interface Issue {
    /** The error message of the issue. */
    readonly message: string;
    /** The path of the issue, if any. */
    readonly path?: ReadonlyArray<PropertyKey | PathSegment> | undefined;
  }

  /** The path segment interface of the issue. */
  export interface PathSegment {
    /** The key representing a path segment. */
    readonly key: PropertyKey;
  }

  /** The Standard types interface. */
  export interface Types<Input = unknown, Output = Input> extends StandardTypedV1.Types<Input, Output> {}

  /** Infers the input type of a Standard. */
  export type InferInput<Schema extends StandardTypedV1> = StandardTypedV1.InferInput<Schema>;

  /** Infers the output type of a Standard. */
  export type InferOutput<Schema extends StandardTypedV1> = StandardTypedV1.InferOutput<Schema>;
}

// The end of the copy: what follows is DomainForge's.

/** SchemaIssue is one issue a validator gives: a field issue's message and path, or a rule's message (no path). */
export type SchemaIssue = { readonly message: string; readonly path?: readonly PathSegment[] };

/** SchemaResult is what validate returns, a StandardSchemaV1.Result: the value, or the issues (each path's segments a string or a number). */
export type SchemaResult<T> = StandardSchemaV1.SuccessResult<T> | { readonly issues: readonly SchemaIssue[] };

/** ObjectSchemaProps are a validator's ~standard: the spec's, with a synchronous validate. */
export interface ObjectSchemaProps<T> extends StandardSchemaV1.Props<T, T> {
  readonly vendor: "domainforge";
  readonly validate: (value: unknown, options?: StandardSchemaV1.Options | undefined) => SchemaResult<T>;
}

/** ObjectSchema is one object's validator: a StandardSchemaV1 whose validate is synchronous. */
export interface ObjectSchema<T> extends StandardSchemaV1<T, T> {
  readonly "~standard": ObjectSchemaProps<T>;
}

/** issuesOf is the issues checkObject's result gives (none when it is ok); it throws as checkObject does. */
function issuesOf(ev: Evaluator, name: string, value: unknown): SchemaIssue[] {
  const { check, paths } = ev.checkObjectPaths(name, value);
  if (check.ok) return [];
  const out: SchemaIssue[] = check.fields.map((f, i) => ({ message: f.message, path: paths[i] ?? [] }));
  for (const r of check.rules) {
    if (r.severity !== "error") continue;
    if (r.result === "fail") out.push({ message: r.message !== "" ? r.message : `rule ${r.id} fails` });
    else if (r.result === "error") out.push({ message: `rule ${r.id} could not be evaluated (${r.error?.kind ?? "error"}): ${r.error?.message ?? ""}` });
    else if (r.result === "unsupported") out.push({ message: `rule ${r.id} is not supported by this evaluator: ${r.error?.message ?? ""}` });
  }
  return out;
}

/** thrown is the message of what checkObject threw, read without trusting it (a getter or a proxy may throw again). */
function thrown(e: unknown): string {
  try {
    if (e instanceof Error && typeof e.message === "string" && e.message !== "") return e.message;
  } catch {
    // fall through
  }
  return "the value could not be checked";
}

/**
 * objectSchema is the object name's validator over ev: validate(value) is
 * { value } (the input itself) when checkObject(name, value) is ok, and
 * otherwise { issues }: each field issue, then each rule of severity
 * error that fails, errs or is unsupported. It never throws: a value
 * checkObject refuses whole is one issue.
 */
export function objectSchema<T>(ev: Evaluator, name: string): ObjectSchema<T> {
  const validate = (value: unknown): SchemaResult<T> => {
    let issues: SchemaIssue[];
    try {
      issues = issuesOf(ev, name, value);
    } catch (e) {
      issues = [{ message: thrown(e) }];
    }
    return issues.length === 0 ? { value: value as T } : { issues };
  };
  return Object.freeze({ "~standard": Object.freeze({ version: 1 as const, vendor: "domainforge" as const, validate }) });
}
