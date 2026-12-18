#ifndef DISCOVERY_MF_HW_WINDOWS_H
#define DISCOVERY_MF_HW_WINDOWS_H

#define COBJMACROS
#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <d3d11.h>
#include <dxgi.h>
#include <mfapi.h>
#include <mfidl.h>
#include <mftransform.h>
#include <mferror.h>
#include <codecapi.h>
#include <stdint.h>

#ifndef DISC_ICODECAPI_DEFINED
#define DISC_ICODECAPI_DEFINED
typedef struct DiscICodecAPI DiscICodecAPI;
typedef struct DiscICodecAPIVtbl {
    HRESULT (STDMETHODCALLTYPE *QueryInterface)(DiscICodecAPI* This, REFIID riid, void** ppvObject);
    ULONG   (STDMETHODCALLTYPE *AddRef)(DiscICodecAPI* This);
    ULONG   (STDMETHODCALLTYPE *Release)(DiscICodecAPI* This);
    HRESULT (STDMETHODCALLTYPE *IsSupported)(DiscICodecAPI* This, const GUID* Api);
    HRESULT (STDMETHODCALLTYPE *IsModifiable)(DiscICodecAPI* This, const GUID* Api);
    HRESULT (STDMETHODCALLTYPE *GetParameterRange)(DiscICodecAPI* This, const GUID* Api, VARIANT* ValueMin, VARIANT* ValueMax, VARIANT* SteppingDelta);
    HRESULT (STDMETHODCALLTYPE *GetParameterValues)(DiscICodecAPI* This, const GUID* Api, VARIANT** Values, ULONG* ValuesCount);
    HRESULT (STDMETHODCALLTYPE *GetDefaultValue)(DiscICodecAPI* This, const GUID* Api, VARIANT* Value);
    HRESULT (STDMETHODCALLTYPE *GetValue)(DiscICodecAPI* This, const GUID* Api, VARIANT* Value);
    HRESULT (STDMETHODCALLTYPE *SetValue)(DiscICodecAPI* This, const GUID* Api, VARIANT* Value);
} DiscICodecAPIVtbl;
struct DiscICodecAPI {
    const DiscICodecAPIVtbl* lpVtbl;
};
#define DiscICodecAPI_SetValue(This, Api, Val) (This)->lpVtbl->SetValue((This), (Api), (Val))
#define DiscICodecAPI_Release(This) (This)->lpVtbl->Release(This)
#endif

#ifdef __cplusplus
extern "C" {
#endif

typedef struct MFHWEncoder MFHWEncoder;

typedef struct {
    int has_h264_hw;
    int has_av1_hw;
    char vendor[64];
    char backend_name[64];
} MFHWCapabilities;

void mf_hw_probe(MFHWCapabilities* out_caps);

MFHWEncoder* mf_hw_create(
    int codec_id,      // 1 = H.264, 2 = AV1
    int width,
    int height,
    int fps,
    int bitrate_kbps,
    uintptr_t d3d11_device_ptr,
    char* out_name,
    int out_name_cap,
    char* out_err,
    int out_err_cap
);

int mf_hw_encode_bgra(
    MFHWEncoder* enc,
    const uint8_t* bgra,
    int stride,
    int64_t pts_100ns,
    int force_keyframe,
    uint8_t** out_data,
    int* out_len,
    int* out_is_keyframe
);

int mf_hw_encode_d3d11_tex(
    MFHWEncoder* enc,
    uintptr_t tex_ptr,
    int64_t pts_100ns,
    int force_keyframe,
    uint8_t** out_data,
    int* out_len,
    int* out_is_keyframe
);

int mf_hw_set_bitrate(MFHWEncoder* enc, int bitrate_kbps);

// Diagnostico do ultimo sample validado (Annex-B / SPS-PPS in-band / sequence header).
typedef struct {
    int valid;                 // 1 se o ultimo encode produziu sample validado
    int is_keyframe;           // 1 se o MFT marcou o sample como clean point (keyframe)
    int is_annexb;             // 1 se o sample comeca com start code 00 00 [00] 01
    int start_code_len;        // 3 ou 4 (0 quando nao e Annex-B)
    int had_inband_sps_pps;    // 1 se o sample traz SPS/PPS in-band
    int seq_header_len;        // bytes de MF_MT_MPEG_SEQUENCE_HEADER capturados (0 = ausente)
    int prepended_seq_header;  // 1 se o sequence header foi prefixado neste sample
    char msg[160];             // descricao legivel para o log do lado Go
} MFHWLastSampleInfo;

// 1 = o encoder usa o MESMO ID3D11Device do capturer (textura zero-copy válida).
// 0 = o MF criou device próprio com VIDEO_SUPPORT (usar EncodeBGRA).
int mf_hw_device_shared(MFHWEncoder* enc);
void mf_hw_last_sample_info(MFHWEncoder* enc, MFHWLastSampleInfo* out);

void mf_hw_destroy(MFHWEncoder* enc);

#ifdef __cplusplus
}
#endif

#endif
