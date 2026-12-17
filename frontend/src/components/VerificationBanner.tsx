import { useMutation } from '@tanstack/react-query'
import { resendVerification } from '../api/endpoints'
import Alert from './Alert'
import Button from './Button'
import { errorMessage } from '../lib/format'

// The nudge for accounts whose address is not verified yet: send the link
// the registration e-mail carried (or should have carried) again.
export default function VerificationBanner() {
  const resend = useMutation({ mutationFn: resendVerification })
  return (
    <div className="mx-auto flex max-w-[1280px] flex-wrap items-center gap-3 px-4 pt-4 sm:px-8">
      <p role="status" className="t-body m-0">
        {resend.data ? resend.data.message : 'Your e-mail address is not verified yet.'}
      </p>
      {!resend.data && (
        <Button variant="secondary" size="s" disabled={resend.isPending} onClick={() => resend.mutate()}>
          Send verification e-mail
        </Button>
      )}
      {resend.isError && <Alert message={errorMessage(resend.error)} />}
    </div>
  )
}