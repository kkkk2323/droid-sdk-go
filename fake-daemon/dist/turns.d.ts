import type { HandlerContext, MethodHandler } from './scenario.js';
export interface StreamedReplyOptions {
    /** Text chunks streamed as assistant_text_delta, in order. */
    deltas: string[];
    /** Gap between deltas. */
    delayMs?: number;
    /** Called after the user message is acknowledged; return false to stop before replying. */
    onTurnStart?: (turn: TurnHandle) => void;
}
export interface TurnHandle {
    sessionId: string;
    turnId: string;
    cancel(): void;
}
/**
 * Handler for `daemon.add_user_message` that echoes the user message and then
 * streams a reply. The returned handler resolves the RPC immediately and runs
 * the turn in the background, like the real Daemon.
 */
export declare function streamedReply(options: StreamedReplyOptions): MethodHandler;
/** 10k of prompt (input + cache read) on every scripted call. */
export declare const LAST_CALL_TOKEN_USAGE: {
    inputTokens: number;
    outputTokens: number;
    cacheCreationTokens: number;
    cacheReadTokens: number;
    thinkingTokens: number;
};
/**
 * Wraps an `add_user_message` handler so that, like the real Daemon, a message
 * arriving mid-turn is held and run after the turn: `end_of_turn` ones first,
 * then `end_of_loop` ones.
 */
export declare function withQueue(handler: MethodHandler): MethodHandler;
/**
 * What daemon.load_session reports of a Session's scripted turn, as the real
 * Daemon does: whether the agent loop runs, the messages it holds for after
 * the turn (queuedMessages), and the requests it admitted
 * (pendingMessageRequestIds: the running turn's and the held ones), the
 * background processes its turns left running (droid 1.0), and how much
 * background work it has (backgroundWork).
 */
export declare function turnLoadState(sessionId: string): Record<string, unknown>;
/** Wraps a `daemon.load_session` handler so that its result reports {@link turnLoadState}. */
export declare function withTurnState(load: MethodHandler): MethodHandler;
/** Handler for `daemon.resolve_queued_user_message`: only `delete` is scripted. */
export declare const resolveQueuedHandler: MethodHandler;
/**
 * Handler for `daemon.interrupt_session`: ends the running turn as cancelled
 * and, like the real Daemon, drops the messages it was holding for it.
 */
export declare const interruptHandler: MethodHandler;
export type { HandlerContext };
export interface PermissionTurnOptions {
    command: string;
    /** Reply streamed after the tool ran. */
    reply: string;
    /** Text of the tool result when allowed. */
    toolOutput?: string;
}
/**
 * Handler for `daemon.add_user_message` where the agent wants to run a shell
 * command and asks every attached Client for permission first (ADR 0003).
 */
export declare function permissionTurn(options: PermissionTurnOptions): MethodHandler;
export interface AskUserTurnOptions {
    question: string;
    options: string[];
    multiSelect?: boolean;
    /**
     * What each option means, index-aligned. With them the agent asks in Claude
     * Code's AskUserQuestion shape, as droid 1.2 does for Anthropic models, and
     * the question the Client gets carries them.
     */
    optionDescriptions?: string[];
}
/** Handler for `daemon.add_user_message` where the agent asks the user a question first. */
export declare function askUserTurn(options: AskUserTurnOptions): MethodHandler;
export interface QueuedAskUserTurnOptions {
    question: string;
    options: string[];
    /** Why the question is asked, shown under it: required on a queued question. */
    context: string;
    /** What the agent streams while the question waits. */
    reply: string;
    /** As AskUserTurnOptions.optionDescriptions. */
    optionDescriptions?: string[];
}
/**
 * Handler for `daemon.add_user_message` where the agent queues a question
 * and keeps working: the tool returns at once and the turn ends with `reply`.
 * As in droid 1.23, the session decides which AskUser calls queue: the call's
 * input says nothing about it, `daemon.ask_user` carries `blocking: false`,
 * and the result's first line is the one record of it in the transcript. The
 * context is the question's own (droid 1.20), not the set's. When a Client
 * answers, the Daemon saves a user-only receipt, reports the set resolved to every Client
 * (`ask_user_resolved`), and gives the agent the record as a user message
 * that starts a turn, as droid 1.1 does.
 */
export declare function queuedAskUserTurn(options: QueuedAskUserTurnOptions): MethodHandler;
export interface BackgroundProcessTurnOptions {
    /** What the Execute call runs in the background. */
    command: string;
    /** Reply streamed once the command started. */
    reply: string;
    pid?: number;
    outputFile?: string;
}
/**
 * Handler for `daemon.add_user_message` where the agent starts a command in
 * the background (Execute with fireAndForget, as droid 1.0 does): the call
 * answers with droid's launch text, the Daemon reports the process with
 * background_processes_changed, and the turn ends with `reply` while the
 * process runs on. {@link killBackgroundProcessHandler} stops it.
 */
export declare function backgroundProcessTurn(options: BackgroundProcessTurnOptions): MethodHandler;
export interface BackgroundScriptTurnOptions {
    /** The command the Script runs once its turn ended. */
    command: string;
    /** Reply streamed once the Script started, which ends the turn. */
    reply: string;
    /** The command's output. */
    toolOutput?: string;
    /** What the Script tells the agent with notify(). */
    notification: string;
    /** Reply of the turn the notification starts. */
    notificationReply: string;
    /** How long the Script waits after its turn ended before it runs the command. */
    delayMs?: number;
}
/**
 * Handler for `daemon.add_user_message` where the agent starts a Script in
 * the background (`// @script: {"startInBackground": true}`), as droid 1.x
 * does: the Script call answers at once that it runs, and the turn ends
 * with `reply`, idle with background work. After `delayMs` the Script runs
 * `command` (its calls are user-only messages tied to the run by
 * scriptExecution), then calls notify(): the Daemon gives the agent
 * `notification` as a model-only message (`script:notify:...`) that starts a
 * turn replying `notificationReply`. The Script then ends, and its end comes
 * as a model-only `script-completion:...` message that starts a last turn.
 */
export declare function backgroundScriptTurn(options: BackgroundScriptTurnOptions): MethodHandler;
/**
 * Handler for `daemon.kill_background_process` (droid 1.0): stops a process a
 * background turn started, reports the list without it, and, as droid does,
 * gives the agent the command's end as a model-only user message
 * (`execute-completion:<tool use>`) that starts a turn.
 */
export declare const killBackgroundProcessHandler: MethodHandler;
export interface TodoTurnOptions {
    todos: Array<{
        id: string;
        content: string;
        status: 'pending' | 'in_progress' | 'completed';
    }>;
    reply: string;
}
/** Handler for `daemon.add_user_message` where the agent writes a task list, then replies. */
export declare function todoTurn(options: TodoTurnOptions): MethodHandler;
/**
 * Handler for `daemon.add_user_message` in a Session started with
 * `structuredOutputFormat`, such as a Memory Session (ADR 0011): the turn ends
 * with a `structured_output` notification carrying `reply(text)`.
 */
export declare function structuredTurn(reply: (text: string) => Record<string, unknown>): MethodHandler;
export interface ScriptTurnOptions {
    /** Reply streamed after the run finished. */
    reply: string;
}
/**
 * Handler for `daemon.add_user_message` where the agent writes one Script
 * that runs two commands. The Daemon reads the calls out of the source and
 * asks for all of them at once; once allowed, each call arrives as a
 * user-only message tagged with the run, as droid 0.231 sends them.
 */
export declare function scriptTurn(options: ScriptTurnOptions): MethodHandler;
export interface SpecTurnOptions {
    plan: string;
    title?: string;
    /** Reply streamed once the plan is approved, and in a Session not in Spec mode. */
    reply: string;
}
/**
 * Handler for `daemon.add_user_message` in a Session in Spec mode: the agent
 * presents the plan with ExitSpecMode and asks for approval, then acts on the
 * answer as droid 0.244 does: stays in Spec mode on `cancel`, leaves it and
 * implements (streams the reply) on `proceed_once` and `proceed_auto_run_*`,
 * and on `proceed_new_session*` creates the implementing Session, which the
 * Client starts when it answered with `clientStartsHandoffSession`. In a
 * Session not in Spec mode, such as that new one, it only streams the reply.
 */
export declare function specTurn(options: SpecTurnOptions): MethodHandler;
