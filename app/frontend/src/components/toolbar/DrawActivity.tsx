import { Check, Loader2, Pause, Timer } from 'lucide-react';
import { useShallow } from 'zustand/react/shallow';
import { useUIStore } from '../../store';
import { canvasCommands } from '../../runtime/bridge';
import { countLabel, formatCount } from '../../lib/format';
import { useCountdown } from '../../hooks/useCountdown';
import type { DrawWait } from '../../types';

/**
 * Draw queue activity, shown as a strip at the top of the toolbar. It opens and
 * closes by animating its height so the rest of the toolbar never jumps. The counts
 * change several times per second: one line of fixed height, text on the left with
 * fixed-width digits, and "Annuler la file" pinned on the right (its place is kept
 * while it is hidden), so nothing moves under the pointer.
 */
export function DrawActivity() {
    const { queued, inFlight, awaiting, waitingFor, resumeAt, limit } = useUIStore(
        useShallow((s) => ({
            queued: s.draw.queued,
            inFlight: s.draw.inFlight,
            awaiting: s.draw.awaiting,
            waitingFor: s.draw.waitingFor,
            resumeAt: s.draw.resumeAt,
            limit: s.draw.limit,
        })),
    );
    const seconds = useCountdown(resumeAt);
    const sending = queued + inFlight;
    const visible = sending + awaiting > 0 || waitingFor !== null;

    let icon;
    let tone;
    let label;
    let detail = '';
    if (waitingFor !== null) {
        icon = waitingFor === 'limit' ? <Timer size={14} aria-hidden="true" /> : <Pause size={14} aria-hidden="true" />;
        tone = 'font-medium text-amber-300';
        label = waitMessage(waitingFor, limit, seconds);
        if (sending > 0) detail = `${countLabel(sending, 'pixel')} en file`;
    } else if (sending > 0) {
        icon = <Loader2 size={14} className="animate-spin text-indigo-300" aria-hidden="true" />;
        tone = 'text-gray-100';
        label = `Envoi de ${countLabel(sending, 'pixel')}…`;
        if (awaiting > 0) detail = `${formatCount(awaiting)} à confirmer`;
    } else if (awaiting > 0) {
        icon = <Loader2 size={14} className="animate-spin text-indigo-300" aria-hidden="true" />;
        tone = 'text-gray-100';
        label = `${formatCount(awaiting)} en attente de confirmation`;
    } else {
        // Shown only while the strip collapses
        icon = <Check size={14} aria-hidden="true" />;
        tone = 'text-emerald-300';
        label = 'Envoyé';
    }

    return (
        <div
            inert={!visible}
            className={
                'grid transition-[grid-template-rows,opacity] duration-200 ease-out ' +
                (visible ? 'grid-rows-[1fr] opacity-100' : 'grid-rows-[0fr] opacity-0')
            }
        >
            <div className="min-h-0 overflow-hidden">
                <div className="mb-2 grid h-10 grid-cols-[minmax(0,1fr)_auto] items-center gap-3 border-b border-gray-700/70 px-2 pb-2 text-xs tabular-nums">
                    <p className={`flex min-w-0 items-center gap-1.5 ${tone}`}>
                        <span className="shrink-0">{icon}</span>
                        <span className="truncate">
                            {label}
                            {detail && <span className="font-normal text-gray-300"> · {detail}</span>}
                        </span>
                    </p>
                    <button
                        type="button"
                        onClick={() => canvasCommands.cancelQueuedDraws()}
                        disabled={queued === 0}
                        aria-hidden={queued === 0}
                        className={
                            'rounded-md px-1.5 py-0.5 font-medium whitespace-nowrap text-red-300 underline-offset-2 transition-colors hover:bg-red-500/15 hover:text-red-200 hover:underline ' +
                            (queued === 0 ? 'invisible' : '')
                        }
                    >
                        Annuler la file
                    </button>
                </div>
            </div>
        </div>
    );
}

function waitMessage(waitingFor: DrawWait, limit: number, seconds: number): string {
    const inSeconds = seconds > 0 ? ` dans ${seconds} s` : '';
    switch (waitingFor) {
        case 'pause':
            return 'Dessin en pause';
        case 'limit':
            if (limit === 0) return 'Dessin bloqué par un administrateur';
            return `Limite de ${countLabel(limit, 'pixel')} par minute${seconds > 0 ? ` · reprise dans ${seconds} s` : ''}`;
        case 'busy':
            return `Serveur occupé · nouvel essai${inSeconds}`;
        case 'offline':
            return 'Hors ligne';
        case 'session':
            return 'Reconnexion nécessaire';
    }
}
