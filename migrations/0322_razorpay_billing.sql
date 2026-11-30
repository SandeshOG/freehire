-- Razorpay is CareerSpark's payment provider (₹49/month, INR): a fourth origin
-- of users.pro_until, beside Stripe, RevenueCat and manual grants. Same shape
-- as 0135: one source column per origin, written only by that origin's sync,
-- and the derived pro_until is the GREATEST of all sources, so one provider's
-- sync can never revoke what another provider sold.
--
-- Razorpay sells Pro only (no Ultra, no API product): only pro_until_razorpay
-- is added. ultra_until keeps its three sources (0141).
--
-- A Razorpay subscription has two identifiers we must remember to re-read it:
-- the customer (razorpay_customer_id) and the subscription itself
-- (razorpay_subscription_id). Both are write-once bindings like Stripe's
-- (see billing_customer.sql): a webhook must never be able to repoint an
-- account at somebody else's subscription.
ALTER TABLE users
    ADD COLUMN razorpay_customer_id text,
    ADD COLUMN razorpay_subscription_id text,
    ADD COLUMN pro_until_razorpay timestamp with time zone;

CREATE UNIQUE INDEX users_razorpay_customer_id_uniq
    ON public.users (razorpay_customer_id) WHERE razorpay_customer_id IS NOT NULL;

CREATE UNIQUE INDEX users_razorpay_subscription_id_uniq
    ON public.users (razorpay_subscription_id) WHERE razorpay_subscription_id IS NOT NULL;

-- Dropped and re-added rather than altered: a plain column cannot be converted
-- to a generated one in place (same as 0135). The two statements are in one
-- file, and the runner wraps this file in a transaction, so there is no instant
-- at which pro_until is missing from a committed state.
ALTER TABLE users DROP COLUMN pro_until;

-- squawk-ignore adding-field-with-default -- Same as 0135: the rewrite and its
-- ACCESS EXCLUSIVE lock are affordable on a fresh CareerSpark users table, and
-- the generated column is what makes the wrong write impossible rather than
-- merely discouraged.
ALTER TABLE users ADD COLUMN pro_until timestamp with time zone GENERATED ALWAYS AS (GREATEST(pro_until_stripe, pro_until_revenuecat, pro_until_granted, pro_until_razorpay)) STORED;
