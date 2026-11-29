/* Host stand-in for the PSA hash call flash_sha256 makes. */
#pragma once
#include <stddef.h>
#include <stdint.h>
typedef int32_t psa_status_t;
typedef uint32_t psa_algorithm_t;
#define PSA_SUCCESS 0
#define PSA_ALG_SHA_256 0x02000009
psa_status_t psa_crypto_init(void);
psa_status_t psa_hash_compute(psa_algorithm_t alg, const uint8_t *in, size_t n,
                              uint8_t *hash, size_t size, size_t *length);
