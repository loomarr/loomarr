import { useState } from "react";

// The slice of the guide query this hook reads.
interface GuideAnswerQuery<T> {
  answered: T | undefined;
  error: unknown;
  isSuccess: boolean;
  isPlaceholderData: boolean;
}

// What the Guide shows through a failure and its retry.
const useGuideAnswer = <T>({ answered, error, isSuccess, isPlaceholderData }: GuideAnswerQuery<T>) => {
  // The newest window that answered. TanStack v5 drops `placeholderData` once the query errors, so
  // a NEW window that fails (a span, a day, two hours on) has no data at all; the Guide the viewer
  // was just looking at stays on screen instead, under the notice, and only a page that has never
  // answered is given to the error.
  const [lastAnswered, setLastAnswered] = useState(answered);
  if (answered && answered !== lastAnswered) setLastAnswered(answered);
  const body = answered ?? lastAnswered;
  // The notice, once a window has failed, holds through its retry (the query is pending again, with
  // no error) until a window answers, so it stays mounted under the focus on its button.
  const [noticeUp, setNoticeUp] = useState(false);
  if (error && !noticeUp) setNoticeUp(true);
  if (noticeUp && isSuccess && !isPlaceholderData) setNoticeUp(false);
  // The window on screen is the last good one, not the one that failed.
  const showingEarlierWindow =
    noticeUp && body !== undefined && (answered === undefined || isPlaceholderData);
  // The same for a Guide that never answered: its error page holds through the retry (the query is
  // pending again, with no error), so its button keeps the focus the viewer put on it.
  const [firstError, setFirstError] = useState<unknown>(null);
  if (error && !body && error !== firstError) setFirstError(error);
  if (body && firstError !== null) setFirstError(null);
  const firstFailed = body === undefined && firstError !== null;
  return { body, noticeUp, showingEarlierWindow, firstError, firstFailed };
};

export { useGuideAnswer };
