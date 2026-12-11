import { describe, expect, it } from 'vitest'
import {
    STREAMING_SNAPSHOT_POLL_INTERVAL_MS,
    STREAMING_SNAPSHOT_STALE_AFTER_MS,
    decideStreamingDelta,
    hydrateStreamingSnapshot,
    isHydratedSnapshotStale,
    parseStreamingSnapshot,
    parseStreamingToolCalls,
    shouldPollStreamingSnapshot,
    toPartialMessage,
} from './streamingSnapshot'

const T0 = 1_700_000_000_000

describe('parseStreamingToolCalls', () => {
    it('keeps decoded objects and drops only the malformed JSON entry', () => {
        const parsed = parseStreamingToolCalls([
            { id: 'call-1', name: 'search' },
            '{"id":"call-2","name":"read"}',
            '{not json',
            null,
        ])
        expect(parsed).toEqual([
            { id: 'call-1', name: 'search' },
            { id: 'call-2', name: 'read' },
        ])
    })

    it('returns an empty list for non-arrays', () => {
        expect(parseStreamingToolCalls(undefined)).toEqual([])
        expect(parseStreamingToolCalls('garbage')).toEqual([])
    })
})

describe('parseStreamingSnapshot', () => {
    it('restores text, reasoning, tool_calls, session_id, seq and updated_at', () => {
        const snapshot = parseStreamingSnapshot({
            session_id: 'sess-1',
            sender_uuid: 'bot-1',
            text: 'partial text',
            reasoning: ['think ', 'more'],
            tool_calls: [{ name: 'search' }],
            seq: 42,
            updated_at: new Date(T0).toISOString(),
        })
        expect(snapshot).toEqual({
            session_id: 'sess-1',
            sender_uuid: 'bot-1',
            text: 'partial text',
            reasoning: ['think ', 'more'],
            tool_calls: [{ name: 'search' }],
            seq: 42,
            updated_at: T0,
        })
    })

    it('survives malformed tool-call JSON without dropping the rest', () => {
        const snapshot = parseStreamingSnapshot({
            session_id: 'sess-1',
            text: 'answer',
            reasoning: ['why'],
            tool_calls: ['{"broken"', { name: 'ok' }],
            seq: 3,
            updated_at: T0,
        })
        expect(snapshot?.text).toBe('answer')
        expect(snapshot?.reasoning).toEqual(['why'])
        expect(snapshot?.tool_calls).toEqual([{ name: 'ok' }])
        expect(snapshot?.seq).toBe(3)
    })

    it('returns null for non-objects', () => {
        expect(parseStreamingSnapshot(null)).toBeNull()
        expect(parseStreamingSnapshot('nope')).toBeNull()
    })
})

describe('hydration staleness', () => {
    it('drops a snapshot older than five minutes', () => {
        const stale = { updated_at: T0 - STREAMING_SNAPSHOT_STALE_AFTER_MS - 1 }
        expect(hydrateStreamingSnapshot(stale, T0)).toBeNull()
        expect(isHydratedSnapshotStale(parseStreamingSnapshot(stale), T0)).toBe(true)
    })

    it('keeps a fresh snapshot and renders it as a partial bubble', () => {
        const fresh = hydrateStreamingSnapshot({ session_id: 's', text: 'x', seq: 7, updated_at: T0 - 1000 }, T0)
        expect(fresh).not.toBeNull()
        expect(toPartialMessage(fresh!)).toMatchObject({ text: 'x', session_id: 's', seq: 7 })
    })

    it('treats a snapshot without a usable timestamp as not live', () => {
        expect(hydrateStreamingSnapshot({ text: 'x' }, T0)).toBeNull()
    })
})

describe('decideStreamingDelta', () => {
    const current = { session_id: 'sess-1', seq: 10, updated_at: T0 }

    it('drops deltas at or below the hydrated seq', () => {
        expect(decideStreamingDelta(current, { session_id: 'sess-1', seq: 10 }, T0)).toBe('drop')
        expect(decideStreamingDelta(current, { session_id: 'sess-1', seq: 9 }, T0)).toBe('drop')
    })

    it('appends the next delta of the same session', () => {
        expect(decideStreamingDelta(current, { session_id: 'sess-1', seq: 11 }, T0)).toBe('append')
    })

    it('restarts the bubble for a new session instead of appending', () => {
        expect(decideStreamingDelta(current, { session_id: 'sess-2', seq: 1 }, T0)).toBe('restart')
    })

    it('restarts when the rendered bubble is stale', () => {
        const stale = { session_id: 'sess-1', seq: 10, updated_at: T0 - STREAMING_SNAPSHOT_STALE_AFTER_MS - 1 }
        expect(decideStreamingDelta(stale, { session_id: 'sess-1', seq: 11 }, T0)).toBe('restart')
    })

    it('restarts when nothing is rendered yet', () => {
        expect(decideStreamingDelta(null, { session_id: 'sess-1', seq: 1 }, T0)).toBe('restart')
    })
})

describe('shouldPollStreamingSnapshot', () => {
    it('polls every 3s while the socket is down and the interaction is active', () => {
        expect(STREAMING_SNAPSHOT_POLL_INTERVAL_MS).toBe(3000)
        expect(shouldPollStreamingSnapshot({ socketOpen: false, isActive: true, snapshot: null })).toBe(true)
    })

    it('does not poll while the socket delivers live frames', () => {
        expect(shouldPollStreamingSnapshot({ socketOpen: true, isActive: true, snapshot: null })).toBe(false)
    })

    it('keeps polling a visible snapshot until the final message appears, then stops', () => {
        const snapshot = parseStreamingSnapshot({ session_id: 's', text: 'x', seq: 1, updated_at: T0 })
        expect(shouldPollStreamingSnapshot({ socketOpen: false, isActive: false, snapshot })).toBe(true)
        expect(shouldPollStreamingSnapshot({ socketOpen: false, isActive: false, snapshot: null })).toBe(false)
    })
})
