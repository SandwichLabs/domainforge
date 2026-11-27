// Standard Schema (docs/generation.md, Standard Schema): a validator for
// each object, over checkObject, with the ~standard interface any Standard
// Schema consumer takes. Imported by index.ts alone (no other runtime file
// imports it).
//
// StandardTypedV1 and StandardSchemaV1 below are copied from the Standard
// Schema spec (https://standardschema.dev; the @standard-schema/spec
// package's src/index.ts, MIT licensed), as the spec asks of a library
// that implements it, unchanged but for formatting.

import type { Decimal } from "./decimal.ts";
import { MAX_ISSUES, type Evaluator, type PathSegment } from "./object.ts";
import type { Double, JsonNumber } from "./payload.ts";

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

/**
 * Checked is a state T as a validate with no issues gives it: no declared
 * field and no list item null (checkObject refuses a null), every other
 * type as T says (another key's value unknown).
 */
export type Checked<T> = T extends Decimal | Double | JsonNumber
  ? T
  : T extends readonly (infer E)[]
    ? Checked<Exclude<E, null>>[]
    : T extends object
      ? { [K in keyof T]: Checked<Exclude<T[K], null>> }
      : T;

/** ObjectSchemaProps are a validator's ~standard: the spec's, with a synchronous validate. */
export interface ObjectSchemaProps<T> extends StandardSchemaV1.Props<T, Checked<T>> {
  readonly vendor: "domainforge";
  readonly validate: (value: unknown, options?: StandardSchemaV1.Options | undefined) => SchemaResult<Checked<T>>;
}

/** ObjectSchema is one object's validator: a StandardSchemaV1 whose validate is synchronous, its input T and its output Checked<T>. */
export interface ObjectSchema<T> extends StandardSchemaV1<T, Checked<T>> {
  readonly "~standard": ObjectSchemaProps<T>;
}

/** MORE_ISSUES is the last issue (no path) when checkObject listed only its first MAX_ISSUES field issues. */
export const MORE_ISSUES = `and more field issues, not listed: checkObject lists at most ${MAX_ISSUES}`;

/** checked is validate's result: the copy checkObject checked when it is ok, else the issues; it throws as checkObject does. */
function checked(ev: Evaluator, name: string, value: unknown): SchemaResult<Record<string, unknown>> {
  const { check, paths, copy } = ev.checkObjectPaths(name, value);
  if (check.ok) return { value: copy() };
  const out: SchemaIssue[] = check.fields.map((f, i) => ({ message: f.message, path: paths[i] ?? [] }));
  for (const r of check.rules) {
    if (r.severity !== "error") continue;
    if (r.result === "fail") out.push({ message: r.message !== "" ? r.message : `rule ${r.id} fails` });
    else if (r.result === "error") out.push({ message: `rule ${r.id} could not be evaluated (${r.error?.kind ?? "error"}): ${r.error?.message ?? ""}` });
    else if (r.result === "unsupported") out.push({ message: `rule ${r.id} is not supported by this evaluator: ${r.error?.message ?? ""}` });
  }
  if (check.truncated === true) out.push({ message: MORE_ISSUES });
  return { issues: out };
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
 * { value } when checkObject(name, value) is ok, the value a copy of the
 * input as it was read and checked (a plain object: each property is read
 * once, before the check, so a getter cannot give the check one value and
 * the caller another), and otherwise { issues }: each field issue, then
 * each rule of severity error that fails, errs or is unsupported, then
 * MORE_ISSUES when the field issues were cut. It never throws: a value
 * checkObject refuses whole is one issue.
 */
export function objectSchema<T>(ev: Evaluator, name: string): ObjectSchema<T> {
  const validate = (value: unknown): SchemaResult<Checked<T>> => {
    try {
      // The copy has T's shape: checkObject found every declared field of its type and none null.
      return checked(ev, name, value) as SchemaResult<Checked<T>>;
    } catch (e) {
      return { issues: [{ message: thrown(e) }] };
    }
  };
  return Object.freeze({ "~standard": Object.freeze({ version: 1 as const, vendor: "domainforge" as const, validate }) });
}
