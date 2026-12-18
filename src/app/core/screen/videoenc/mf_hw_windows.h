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
void mf_hw_destroy(MFHWEncoder* enc);

#ifdef __cplusplus
}
#endif

#endif
