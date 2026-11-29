import { Check, Loader2, Pause, Timer } from 'lucide-react';
import { useShallow } from 'zustand/react/shallow';
import { useUIStore } from '../../store';
import { canvasCommands } from '../../runtime/bridge';
import { countLabel, formatCount } from '../../lib/format';
import { useCountdown } from '../../hooks/useCountdown';
import type { DrawWait } from '../../types';

/**
 * Draw queue activity, shown as a strip at the top of the toolbar. It opens and
 * closes by animating its height so the rest of the toolbar never jumps.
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
    const inQueue = sending > 0 && <span className="font-normal text-gray-300"> · {countLabel(sending, 'pixel')} en file</span>;

    let main;
    if (waitingFor !== null) {
        main = (
            <span className="inline-flex items-center gap-1.5 font-medium text-amber-300">
                {waitingFor === 'limit' ? <Timer size={14} aria-hidden="true" /> : <Pause size={14} aria-hidden="true" />}
                {waitMessage(waitingFor, limit, seconds)}
                {inQueue}
            </span>
        );
    } else if (sending > 0) {
        main = (
            <span className="inline-flex items-center gap-1.5 text-gray-100">
                <Loader2 size={14} className="animate-spin text-indigo-300" aria-hidden="true" />
                Envoi de {countLabel(sending, 'pixel')}…
            </span>
        );
    } else if (awaiting > 0) {
        main = (
            <span className="inline-flex items-center gap-1.5 text-gray-100">
                <Loader2 size={14} className="animate-spin text-indigo-300" aria-hidden="true" />
                {formatCount(awaiting)} en attente de confirmation
            </span>
        );
    } else {
        // Shown only while the strip collapses
        main = (
            <span className="inline-flex items-center gap-1.5 text-emerald-300">
                <Check size={14} aria-hidden="true" />
                Envoyé
            </span>
        );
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
                <div className="mb-2 flex min-h-8 flex-wrap items-center justify-center gap-x-3 gap-y-1 border-b border-gray-700/70 px-2 pb-2 text-xs">
                    {main}
                    {awaiting > 0 && (sending > 0 || waitingFor !== null) && (
                        <span className="text-gray-300">{formatCount(awaiting)} en attente de confirmation</span>
                    )}
                    {queued > 0 && (
                        <button
                            type="button"
                            onClick={() => canvasCommands.cancelQueuedDraws()}
                            className="rounded-md px-1.5 py-0.5 font-medium text-red-300 underline-offset-2 transition-colors hover:bg-red-500/15 hover:text-red-200 hover:underline"
                        >
                            Annuler la file
                        </button>
                    )}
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
