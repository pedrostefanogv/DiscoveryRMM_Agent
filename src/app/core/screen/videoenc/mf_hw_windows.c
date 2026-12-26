#include "mf_hw_windows.h"
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

// Explicit GUID definitions for MinGW-w64 compatibility.
static const GUID DISC_MF_MT_MAJOR_TYPE = {0x48eba18e, 0xf8c9, 0x4687, {0xbf, 0x11, 0x0a, 0x74, 0xc9, 0xf9, 0x6a, 0x8f}};
static const GUID DISC_MF_MT_SUBTYPE = {0xf7e34c9a, 0x42e8, 0x4714, {0xb7, 0x4b, 0xcb, 0x29, 0xd7, 0x2c, 0x35, 0xe5}};
static const GUID DISC_MF_MT_AVG_BITRATE = {0x20332624, 0xfb0d, 0x4d9e, {0xbd, 0x0d, 0xcb, 0xf6, 0x78, 0x6c, 0x10, 0x2e}};
static const GUID DISC_MF_MT_INTERLACE_MODE = {0xe2724bb8, 0xe676, 0x4806, {0xb4, 0xb2, 0xa8, 0xd6, 0xef, 0xb4, 0x4f, 0xd1}};
static const GUID DISC_MF_MT_FRAME_SIZE = {0x1652c33d, 0xd6b2, 0x4012, {0xb8, 0x34, 0x72, 0x03, 0x08, 0x49, 0xa3, 0x7d}};
static const GUID DISC_MF_MT_FRAME_RATE = {0xc459a2e8, 0x3d2c, 0x4e44, {0xb1, 0x32, 0xfe, 0xe5, 0x15, 0x6c, 0x7b, 0xb0}};
static const GUID DISC_MF_MT_PIXEL_ASPECT_RATIO = {0xc6376a1e, 0x8d0a, 0x4027, {0xbe, 0x45, 0x6d, 0x9a, 0x0a, 0xd3, 0x9b, 0xb6}};
static const GUID DISC_MF_MT_MPEG2_PROFILE = {0xad76a80b, 0x2d5c, 0x4e0b, {0xb3, 0x75, 0x64, 0xe5, 0x20, 0x13, 0x70, 0x36}};
static const GUID DISC_MF_MT_YUV_MATRIX = {0x3e23d450, 0x2c75, 0x4d25, {0xa0, 0x0e, 0xb9, 0x16, 0x70, 0xd1, 0x23, 0x27}};
static const GUID DISC_MF_MT_VIDEO_NOMINAL_RANGE = {0xc21b8ee5, 0xb956, 0x4071, {0x8d, 0xaf, 0x32, 0x5e, 0xdf, 0x5c, 0xab, 0x11}};

static const GUID DISC_MFMediaType_Video = {0x73646976, 0x0000, 0x0010, {0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71}};
static const GUID DISC_MFVideoFormat_H264 = {0x34363248, 0x0000, 0x0010, {0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71}};
static const GUID DISC_MFVideoFormat_AV1  = {0x31305641, 0x0000, 0x0010, {0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71}};
static const GUID DISC_MFVideoFormat_NV12 = {0x3231564E, 0x0000, 0x0010, {0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71}};
static const GUID DISC_MFT_CATEGORY_VIDEO_ENCODER = {0xf79eac7d, 0xe545, 0x4387, {0xbd, 0xee, 0xd6, 0x47, 0xd7, 0xbd, 0xe4, 0x2a}};
static const GUID DISC_MFT_FRIENDLY_NAME_Attribute = {0x314ffbae, 0x5b41, 0x4c95, {0x9c, 0x19, 0x4e, 0x7d, 0x58, 0x6f, 0xac, 0xe3}};
static const GUID DISC_MF_TRANSFORM_ASYNC = {0xf81a699a, 0x649a, 0x497d, {0x8f, 0x73, 0x29, 0xf7, 0xfe, 0xd5, 0xad, 0x5a}};
static const GUID DISC_MF_TRANSFORM_ASYNC_UNLOCK = {0xe5666d6b, 0x3422, 0x4eb6, {0xa4, 0x21, 0xda, 0x7d, 0xb1, 0xf8, 0xe2, 0x07}};
static const GUID DISC_MF_SA_D3D11_AWARE = {0x206b4fc8, 0xfcf9, 0x4c51, {0xaf, 0xe3, 0x97, 0x64, 0x36, 0x9e, 0x33, 0xa0}};

static const GUID DISC_CODECAPI_AVLowLatencyMode = {0x9c27891a, 0xed7a, 0x40e1, {0x88, 0xe8, 0xb2, 0x27, 0x27, 0xa0, 0x24, 0xee}};
static const GUID DISC_CODECAPI_AVEncMPVDefaultBPictureCount = {0x8d390aac, 0xdc5c, 0x4200, {0xb5, 0x7f, 0x81, 0x4d, 0x04, 0xba, 0xba, 0xb2}};
static const GUID DISC_CODECAPI_AVEncMPVGOPSize = {0x95f31b26, 0x95a4, 0x41aa, {0x93, 0x03, 0x24, 0x6a, 0x7f, 0xc6, 0xee, 0xf1}};
static const GUID DISC_CODECAPI_AVEncCommonRateControlMode = {0x1c0608e9, 0x370c, 0x4710, {0x8a, 0x58, 0xcb, 0x61, 0x81, 0xc4, 0x24, 0x23}};
static const GUID DISC_CODECAPI_AVEncCommonMeanBitRate = {0xf7222374, 0x2144, 0x4815, {0xb5, 0x50, 0xa3, 0x7f, 0x8e, 0x12, 0xee, 0x52}};
static const GUID DISC_CODECAPI_AVEncCommonMaxBitRate = {0x9651eae4, 0x39b9, 0x4ebf, {0x85, 0xef, 0xd7, 0xf4, 0x44, 0xec, 0x74, 0x65}};
static const GUID DISC_CODECAPI_AVEncVideoForceKeyFrame = {0x398c1b98, 0x8353, 0x475a, {0x9e, 0xf2, 0x8f, 0x26, 0x5d, 0x26, 0x03, 0x45}};
static const GUID DISC_MFSampleExtension_CleanPoint = {0x9cdf01d8, 0xa0f0, 0x43ba, {0xb0, 0x77, 0xea, 0xa0, 0x6c, 0xd7, 0x28, 0x43}};
// {3c036de7-3ad0-4c9e-9216-ee6d6ac21cb3} MF_MT_MPEG_SEQUENCE_HEADER {BLOB}
// (valor conferido no SDK 10.0.26100.0 e no mfapi.h do MinGW-w64).
static const GUID DISC_MF_MT_MPEG_SEQUENCE_HEADER = {0x3c036de7, 0x3ad0, 0x4c9e, {0x92, 0x16, 0xee, 0x6d, 0x6a, 0xc2, 0x1c, 0xb3}};

static const IID DISC_IID_ICodecAPI = {0x901db4c7, 0x31ce, 0x41a2, {0x85, 0xdc, 0x8f, 0xa0, 0xbf, 0x41, 0xb8, 0xda}};
static const IID DISC_IID_ID3D11VideoDevice = {0x10EC4D5B, 0x975A, 0x4689, {0xB9, 0xE4, 0xD0, 0xAA, 0xC3, 0x0F, 0xE3, 0x33}};
static const IID DISC_IID_ID3D11VideoContext = {0x61F21C45, 0x3C0E, 0x4a74, {0x9C, 0xEA, 0x67, 0x10, 0x0D, 0x9A, 0xD5, 0xE4}};
static const IID DISC_IID_ID3D10Multithread = {0x9B7E4E00, 0x342C, 0x4106, {0xA1, 0x9F, 0x4F, 0x27, 0x04, 0xF6, 0x89, 0xF0}};
static const IID DISC_IID_ID3D11Texture2D = {0x6f15aaf2, 0xd208, 0x4e89, {0x9a, 0xb4, 0x48, 0x95, 0x35, 0xd3, 0x4f, 0x9c}};
static const IID DISC_IID_IMFMediaEventGenerator = {0x2cd0bd52, 0xbcd5, 0x4b89, {0xb6, 0x2c, 0xea, 0xdc, 0x0c, 0x03, 0x1e, 0x7d}};
static const IID DISC_IID_IMFShutdown = {0x97ec2ea4, 0x0e42, 0x4937, {0x97, 0xac, 0x9d, 0x6d, 0x32, 0x88, 0x24, 0xe1}};

// ATENÇÃO: valores do enum MFT_ENUM_FLAG (Windows SDK). HARDWARE = 0x4 —
// 0x8 é FIELDOFUSE. Estava 0x8 e por isso MFTEnumEx(HARDWARE) nunca retornava
// nada: a sonda dizia h264HW=false e o encoder caía para OpenH264 (SW) em
// qualquer GPU. Confirmado nesta máquina (AMD Radeon): 0x4 → AMDh264Encoder.
#define DISC_MFT_ENUM_FLAG_ASYNCMFT 0x00000002
#define DISC_MFT_ENUM_FLAG_HARDWARE 0x00000004
#define DISC_MFT_ENUM_FLAG_SORTANDFILTER 0x00000040
#define DISC_METransformNeedInput 602
#define DISC_METransformHaveOutput 603
// Codigos de retorno (mferror.h) usados no caminho async (ex.: Intel Quick Sync).
#define DISC_MF_EVENT_FLAG_NO_WAIT 0x00000001
#define DISC_MF_E_NOTACCEPTING 0xC00D36B5
#define DISC_MF_E_TRANSFORM_STREAM_CHANGE 0xC00D6D61
#define DISC_eAVEncCommonRateControlMode_CBR 0
#define DISC_eAVEncCommonRateControlMode_PeakConstrainedVBR 1
#define DISC_eAVEncH264VProfile_Base 66
#define DISC_eAVEncH264VProfile_Main 77
#define DISC_MFVideoTransferMatrix_BT709 1
#define DISC_MFNominalRange_16_235 2
#define DISC_NV12_RING_SIZE 4

struct MFHWEncoder {
    int codec_id;
    int width;
    int height;
    int fps;
    int bitrate_kbps;
    int com_initialized;
    DWORD com_thread_id;

    IMFTransform* mft;
    IMFMediaEventGenerator* event_gen;
    int is_async;
    int need_input_ready;
    int pending_outputs;
    DiscICodecAPI* codec_api;
    IMFDXGIDeviceManager* dev_mgr;

    ID3D11Device* d3d_dev;
    ID3D11DeviceContext* d3d_ctx;
    // device_shared: 1 quando usamos o MESMO ID3D11Device do capturer (textura
    // zero-copy é válida). Se o MF precisou criar um device próprio com
    // VIDEO_SUPPORT, texturas do capturer NÃO podem ser usadas (outro device).
    int device_shared;

    ID3D11VideoDevice* vid_dev;
    ID3D11VideoContext* vid_ctx;
    ID3D11VideoProcessorEnumerator* vp_enum;
    ID3D11VideoProcessor* vp;

    ID3D11Texture2D* staging_bgra;
    ID3D11VideoProcessorInputView* bgra_in_view;
    ID3D11Texture2D* nv12_tex[DISC_NV12_RING_SIZE];
    ID3D11VideoProcessorOutputView* nv12_out_view[DISC_NV12_RING_SIZE];
    int nv12_ring_idx;
    ID3D11Texture2D* nv12_cpu_staging;
    int use_d3d_manager;

    uint8_t* out_buf;
    int out_cap;

    // SPS/PPS out-of-band publicado em MF_MT_MPEG_SEQUENCE_HEADER e
    // diagnostico do ultimo sample (validacao Annex-B exposta ao Go).
    uint8_t* seq_header;
    int seq_header_len;
    int seq_header_probe_tries;
    int seq_header_prepended;
    int last_sample_valid;
    int last_sample_is_keyframe;
    int last_sample_annexb;
    int last_sample_start_code_len;
    int last_sample_inband_sps_pps;
    char last_sample_msg[160];
    HRESULT last_input_drain_hr;
};

static inline UINT64 pack_u32_pair(UINT32 hi, UINT32 lo) {
    return (((UINT64)hi) << 32) | (UINT64)lo;
}

static void set_err(char* buf, int cap, const char* msg, HRESULT hr) {
    if (!buf || cap <= 0) return;
    snprintf(buf, (size_t)cap, "%s (hr=0x%08lx)", msg, (unsigned long)hr);
}

static void classify_mft_vendor(IMFActivate* act, char* out_vendor, int cap, char* out_backend, int bcap) {
    WCHAR* wname = NULL;
    UINT32 len = 0;
    const char* vendor = "Microsoft/HW";
    const char* backend = "mf-hw";
    if (SUCCEEDED(IMFActivate_GetAllocatedString(act, &DISC_MFT_FRIENDLY_NAME_Attribute, &wname, &len)) && wname) {
        char utf8[256] = {0};
        WideCharToMultiByte(CP_UTF8, 0, wname, -1, utf8, sizeof(utf8) - 1, NULL, NULL);
        CoTaskMemFree(wname);
        if (strstr(utf8, "NVIDIA") || strstr(utf8, "NVENC")) {
            vendor = "NVIDIA";
            backend = "mf-hw-nvenc";
        } else if (strstr(utf8, "AMD") || strstr(utf8, "AMF")) {
            vendor = "AMD";
            backend = "mf-hw-amf";
        } else if (strstr(utf8, "Intel") || strstr(utf8, "Quick Sync")) {
            vendor = "Intel";
            backend = "mf-hw-qsv";
        }
    }
    if (out_vendor && cap > 0) snprintf(out_vendor, (size_t)cap, "%s", vendor);
    if (out_backend && bcap > 0) snprintf(out_backend, (size_t)bcap, "%s", backend);
}

// Comprimento do start code Annex-B no inicio do buffer (0 = nao e Annex-B).
static int annexb_start_code_len(const uint8_t* p, int len) {
    if (!p || len < 3) return 0;
    if (len >= 4 && p[0] == 0x00 && p[1] == 0x00 && p[2] == 0x00 && p[3] == 0x01) return 4;
    if (p[0] == 0x00 && p[1] == 0x00 && p[2] == 0x01) return 3;
    return 0;
}

// Inspeciona NALs Annex-B H.264 em uma única passada usando memchr para 0x00,
// identificando presença de SPS (7), PPS (8) e IDR (5).
static void annexb_inspect(const uint8_t* buf, int len, int* has_sps, int* has_pps, int* has_idr) {
    int sps = 0, pps = 0, idr = 0;
    int off = 0;
    while (off + 3 <= len) {
        int sc = annexb_start_code_len(buf + off, len - off);
        if (sc == 0) break;
        off += sc;
        if (off >= len) break;
        int nal_type = buf[off] & 0x1F;
        if (nal_type == 7) sps = 1;
        else if (nal_type == 8) pps = 1;
        else if (nal_type == 5) idr = 1;
        if (sps && pps && idr) break;

        int pos = off + 1;
        int found = 0;
        while (pos + 3 <= len) {
            const uint8_t* z = (const uint8_t*)memchr(buf + pos, 0x00, (size_t)(len - pos - 2));
            if (!z) break;
            int idx = (int)(z - buf);
            if (annexb_start_code_len(buf + idx, len - idx) > 0) {
                off = idx;
                found = 1;
                break;
            }
            pos = idx + 1;
        }
        if (!found) break;
    }
    if (has_sps) *has_sps = sps;
    if (has_pps) *has_pps = pps;
    if (has_idr) *has_idr = idr;
}

// Copia o MF_MT_MPEG_SEQUENCE_HEADER (size + data) do media type se presente.
static void capture_seq_header_from_type(MFHWEncoder* enc, IMFMediaType* mt) {
    if (!enc || !mt || enc->seq_header) return;
    UINT8* blob = NULL;
    UINT32 blob_len = 0;
    if (SUCCEEDED(IMFMediaType_GetAllocatedBlob(mt, &DISC_MF_MT_MPEG_SEQUENCE_HEADER, &blob, &blob_len)) && blob && blob_len > 0) {
        uint8_t* copy = (uint8_t*)malloc((size_t)blob_len);
        if (copy) {
            memcpy(copy, blob, (size_t)blob_len);
            enc->seq_header = copy;
            enc->seq_header_len = (int)blob_len;
        }
    }
    if (blob) CoTaskMemFree(blob);
}

static void capture_seq_header_from_transform(MFHWEncoder* enc) {
    if (!enc || !enc->mft || enc->seq_header) return;
    IMFMediaType* cur = NULL;
    if (SUCCEEDED(IMFTransform_GetOutputCurrentType(enc->mft, 0, &cur)) && cur) {
        capture_seq_header_from_type(enc, cur);
        IMFMediaType_Release(cur);
    }
}

static volatile LONG g_mf_init_state = 0; // 0=uninit, 1=initing, 2=ready

static HRESULT ensure_mf_started(void) {
    for (;;) {
        LONG st = InterlockedCompareExchange(&g_mf_init_state, 1, 0);
        if (st == 2) return S_OK;
        if (st == 0) {
            HRESULT hr = MFStartup(MF_VERSION, MFSTARTUP_NOSOCKET);
            if (SUCCEEDED(hr)) {
                InterlockedExchange(&g_mf_init_state, 2);
                return S_OK;
            }
            InterlockedExchange(&g_mf_init_state, 0);
            return hr;
        }
        Sleep(1);
    }
}

void mf_hw_probe(MFHWCapabilities* out_caps) {
    if (!out_caps) return;
    memset(out_caps, 0, sizeof(*out_caps));

    HRESULT hr_com = CoInitializeEx(NULL, COINIT_MULTITHREADED);
    HRESULT hr_mf = ensure_mf_started();
    if (FAILED(hr_mf)) {
        if (hr_com == S_OK || hr_com == S_FALSE) CoUninitialize();
        return;
    }

    MFT_REGISTER_TYPE_INFO out_h264 = {DISC_MFMediaType_Video, DISC_MFVideoFormat_H264};
    IMFActivate** acts = NULL;
    UINT32 count = 0;
    const UINT32 enum_flags = DISC_MFT_ENUM_FLAG_HARDWARE | DISC_MFT_ENUM_FLAG_ASYNCMFT | DISC_MFT_ENUM_FLAG_SORTANDFILTER;
    if (SUCCEEDED(MFTEnumEx(DISC_MFT_CATEGORY_VIDEO_ENCODER, enum_flags, NULL, &out_h264, &acts, &count)) && count > 0) {
        out_caps->has_h264_hw = 1;
        classify_mft_vendor(acts[0], out_caps->vendor, sizeof(out_caps->vendor), out_caps->backend_name, sizeof(out_caps->backend_name));
        for (UINT32 i = 0; i < count; i++) IMFActivate_Release(acts[i]);
        CoTaskMemFree(acts);
    }

    MFT_REGISTER_TYPE_INFO out_av1 = {DISC_MFMediaType_Video, DISC_MFVideoFormat_AV1};
    acts = NULL;
    count = 0;
    if (SUCCEEDED(MFTEnumEx(DISC_MFT_CATEGORY_VIDEO_ENCODER, enum_flags, NULL, &out_av1, &acts, &count)) && count > 0) {
        out_caps->has_av1_hw = 1;
        if (!out_caps->has_h264_hw) {
            classify_mft_vendor(acts[0], out_caps->vendor, sizeof(out_caps->vendor), out_caps->backend_name, sizeof(out_caps->backend_name));
        }
        for (UINT32 i = 0; i < count; i++) IMFActivate_Release(acts[i]);
        CoTaskMemFree(acts);
    }

    // A enumeração chegava a anunciar AV1 da AMD que devolvia MF_E_NOTACCEPTING
    // no PRIMEIRO ProcessInput (c00d36b5) e deixava a sessão sem vídeo. Só
    // anunciamos AV1 após um encode real de um quadro; se falhar, o seletor
    // continua em H.264. O custo é pago uma vez (resultado fica em cache).
    if (out_caps->has_av1_hw) {
        const int sw = 640, sh = 360;
        char smoke_name[64] = {0}, smoke_err[160] = {0};
        MFHWEncoder* smoke = mf_hw_create(2, sw, sh, 30, 1000, 0, smoke_name, sizeof(smoke_name), smoke_err, sizeof(smoke_err));
        int ok = 0;
        if (smoke) {
            uint8_t* frame = (uint8_t*)calloc((size_t)sw * (size_t)sh * 4, 1);
            if (frame) {
                uint8_t* out = NULL;
                int out_len = 0, out_key = 0;
                int rc = mf_hw_encode_bgra(smoke, frame, sw * 4, 0, 1, &out, &out_len, &out_key);
                ok = (rc == 0 && out != NULL && out_len > 0);
                free(frame);
            }
            mf_hw_destroy(smoke);
        }
        if (!ok) {
            fprintf(stderr, "[mf-hw] AV1 enumerado mas falhou no smoke encode; AV1HW desativado (%s)\n", smoke_err[0] ? smoke_err : "sem sample");
            out_caps->has_av1_hw = 0;
        }
    }

    if (hr_com == S_OK || hr_com == S_FALSE) CoUninitialize();
}

// O device expõe ID3D11VideoDevice? Só devices criados com
// D3D11_CREATE_DEVICE_VIDEO_SUPPORT (ou drivers que exponham a interface)
// respondem. O device do capturer go-d3d é criado com flags=0 →
// QueryInterface devolve E_NOINTERFACE (0x80004002).
static int d3d11_supports_video_device(ID3D11Device* dev) {
    if (!dev) return 0;
    ID3D11VideoDevice* vd = NULL;
    HRESULT hr = ID3D11Device_QueryInterface(dev, &DISC_IID_ID3D11VideoDevice, (void**)&vd);
    if (FAILED(hr) || !vd) return 0;
    ID3D11VideoDevice_Release(vd);
    return 1;
}

// Devolve o adaptador DXGI do device (AddRef). Usar o MESMO adaptador ao
// criar o device com VIDEO_SUPPORT evita cair no adaptador default de uma
// sessão remota/serviço, que pode não expor ID3D11VideoDevice.
static IDXGIAdapter* d3d11_get_adapter(ID3D11Device* dev) {
    if (!dev) return NULL;
    IDXGIDevice* dxgi_dev = NULL;
    HRESULT hr = ID3D11Device_QueryInterface(dev, &IID_IDXGIDevice, (void**)&dxgi_dev);
    if (FAILED(hr) || !dxgi_dev) return NULL;
    IDXGIAdapter* adapter = NULL;
    hr = IDXGIDevice_GetAdapter(dxgi_dev, &adapter);
    IDXGIDevice_Release(dxgi_dev);
    return SUCCEEDED(hr) ? adapter : NULL;
}

static HRESULT try_create_video_support_device(IDXGIAdapter* adapter, ID3D11Device** out_dev, ID3D11DeviceContext** out_ctx) {
    UINT flags = D3D11_CREATE_DEVICE_VIDEO_SUPPORT | D3D11_CREATE_DEVICE_BGRA_SUPPORT;
    D3D_FEATURE_LEVEL fl;
    D3D_DRIVER_TYPE driver = adapter ? D3D_DRIVER_TYPE_UNKNOWN : D3D_DRIVER_TYPE_HARDWARE;
    HRESULT hr = D3D11CreateDevice((IDXGIAdapter*)adapter, driver, NULL, flags, NULL, 0, D3D11_SDK_VERSION, out_dev, &fl, out_ctx);
    if (FAILED(hr)) return hr;
    if (d3d11_supports_video_device(*out_dev)) return S_OK;
    if (*out_ctx) { ID3D11DeviceContext_Release(*out_ctx); *out_ctx = NULL; }
    if (*out_dev) { ID3D11Device_Release(*out_dev); *out_dev = NULL; }
    return E_NOINTERFACE;
}

// Ordem: adaptador do capturer, device default e, por fim, todos os adaptadores
// hardware. Só aceitamos um device que responda ID3D11VideoDevice; antes o
// primeiro D3D11CreateDevice podia "ter sucesso" sem a interface e o MF morria.
static HRESULT create_video_support_device(IDXGIAdapter* preferred, ID3D11Device** out_dev, ID3D11DeviceContext** out_ctx) {
    *out_dev = NULL; *out_ctx = NULL;
    HRESULT last = E_NOINTERFACE;
    if (preferred) {
        HRESULT hr = try_create_video_support_device(preferred, out_dev, out_ctx);
        if (SUCCEEDED(hr)) return hr;
        last = hr;
    }
    HRESULT hr = try_create_video_support_device(NULL, out_dev, out_ctx);
    if (SUCCEEDED(hr)) return hr;
    last = hr;

    IDXGIFactory1* factory = NULL;
    hr = CreateDXGIFactory1(&IID_IDXGIFactory1, (void**)&factory);
    if (FAILED(hr) || !factory) return FAILED(last) ? last : hr;
    for (UINT i = 0; ; i++) {
        IDXGIAdapter1* adapter = NULL;
        hr = IDXGIFactory1_EnumAdapters1(factory, i, &adapter);
        if (hr == DXGI_ERROR_NOT_FOUND || !adapter) break;
        if (FAILED(hr)) { last = hr; break; }
        DXGI_ADAPTER_DESC1 desc;
        if (SUCCEEDED(IDXGIAdapter1_GetDesc1(adapter, &desc)) && !(desc.Flags & DXGI_ADAPTER_FLAG_SOFTWARE)) {
            hr = try_create_video_support_device((IDXGIAdapter*)adapter, out_dev, out_ctx);
            if (SUCCEEDED(hr)) { IDXGIAdapter1_Release(adapter); IDXGIFactory1_Release(factory); return hr; }
            last = hr;
        }
        IDXGIAdapter1_Release(adapter);
    }
    IDXGIFactory1_Release(factory);
    return last;
}

static HRESULT init_video_processor(MFHWEncoder* enc, const char** stage) {
    if (stage) *stage = "QueryInterface(ID3D11VideoDevice)";
    HRESULT hr = ID3D11Device_QueryInterface(enc->d3d_dev, &DISC_IID_ID3D11VideoDevice, (void**)&enc->vid_dev);
    if (FAILED(hr)) return hr;

    if (stage) *stage = "QueryInterface(ID3D11VideoContext)";
    hr = ID3D11DeviceContext_QueryInterface(enc->d3d_ctx, &DISC_IID_ID3D11VideoContext, (void**)&enc->vid_ctx);
    if (FAILED(hr)) return hr;

    if (stage) *stage = "CreateVideoProcessorEnumerator";

    D3D11_VIDEO_PROCESSOR_CONTENT_DESC desc;
    memset(&desc, 0, sizeof(desc));
    desc.InputFrameFormat = D3D11_VIDEO_FRAME_FORMAT_PROGRESSIVE;
    desc.InputWidth = (UINT)enc->width;
    desc.InputHeight = (UINT)enc->height;
    desc.OutputWidth = (UINT)enc->width;
    desc.OutputHeight = (UINT)enc->height;
    desc.Usage = D3D11_VIDEO_USAGE_OPTIMAL_SPEED;

    hr = ID3D11VideoDevice_CreateVideoProcessorEnumerator(enc->vid_dev, &desc, &enc->vp_enum);
    if (FAILED(hr)) return hr;

    if (stage) *stage = "CreateVideoProcessor";
    hr = ID3D11VideoDevice_CreateVideoProcessor(enc->vid_dev, enc->vp_enum, 0, &enc->vp);
    if (FAILED(hr)) return hr;

    if (stage) *stage = "CreateTexture2D(BGRA)";
    D3D11_TEXTURE2D_DESC bgra_desc;
    memset(&bgra_desc, 0, sizeof(bgra_desc));
    bgra_desc.Width = (UINT)enc->width;
    bgra_desc.Height = (UINT)enc->height;
    bgra_desc.MipLevels = 1;
    bgra_desc.ArraySize = 1;
    bgra_desc.Format = DXGI_FORMAT_B8G8R8A8_UNORM;
    bgra_desc.SampleDesc.Count = 1;
    bgra_desc.Usage = D3D11_USAGE_DEFAULT;
    bgra_desc.BindFlags = D3D11_BIND_RENDER_TARGET | D3D11_BIND_SHADER_RESOURCE;
    hr = ID3D11Device_CreateTexture2D(enc->d3d_dev, &bgra_desc, NULL, &enc->staging_bgra);
    if (FAILED(hr)) return hr;

    if (stage) *stage = "CreateVideoProcessorInputView(BGRA)";
    D3D11_VIDEO_PROCESSOR_INPUT_VIEW_DESC ivd;
    memset(&ivd, 0, sizeof(ivd));
    ivd.ViewDimension = D3D11_VPIV_DIMENSION_TEXTURE2D;
    hr = ID3D11VideoDevice_CreateVideoProcessorInputView(enc->vid_dev, (ID3D11Resource*)enc->staging_bgra, enc->vp_enum, &ivd, &enc->bgra_in_view);
    if (FAILED(hr)) return hr;

    if (stage) *stage = "CreateTexture2D(NV12 ring)";
    D3D11_TEXTURE2D_DESC nv12_desc;
    memset(&nv12_desc, 0, sizeof(nv12_desc));
    nv12_desc.Width = (UINT)enc->width;
    nv12_desc.Height = (UINT)enc->height;
    nv12_desc.MipLevels = 1;
    nv12_desc.ArraySize = 1;
    nv12_desc.Format = DXGI_FORMAT_NV12;
    nv12_desc.SampleDesc.Count = 1;
    nv12_desc.Usage = D3D11_USAGE_DEFAULT;
    nv12_desc.BindFlags = D3D11_BIND_RENDER_TARGET | D3D11_BIND_VIDEO_ENCODER;
    for (int i = 0; i < DISC_NV12_RING_SIZE; i++) {
        hr = ID3D11Device_CreateTexture2D(enc->d3d_dev, &nv12_desc, NULL, &enc->nv12_tex[i]);
        if (FAILED(hr) && i == 0 && (nv12_desc.BindFlags & D3D11_BIND_VIDEO_ENCODER)) {
            // Fallback without BIND_VIDEO_ENCODER flag if driver doesn't allow it.
            nv12_desc.BindFlags = D3D11_BIND_RENDER_TARGET;
            hr = ID3D11Device_CreateTexture2D(enc->d3d_dev, &nv12_desc, NULL, &enc->nv12_tex[i]);
        }
        if (FAILED(hr)) return hr;

        if (stage) *stage = "CreateVideoProcessorOutputView";
        D3D11_VIDEO_PROCESSOR_OUTPUT_VIEW_DESC ovd;
        memset(&ovd, 0, sizeof(ovd));
        ovd.ViewDimension = D3D11_VPOV_DIMENSION_TEXTURE2D;
        hr = ID3D11VideoDevice_CreateVideoProcessorOutputView(enc->vid_dev, (ID3D11Resource*)enc->nv12_tex[i], enc->vp_enum, &ovd, &enc->nv12_out_view[i]);
        if (FAILED(hr)) return hr;
    }
    enc->nv12_ring_idx = 0;

    if (stage) *stage = "CreateTexture2D(NV12 staging)";
    D3D11_TEXTURE2D_DESC st_nv12 = nv12_desc;
    st_nv12.Usage = D3D11_USAGE_STAGING;
    st_nv12.BindFlags = 0;
    st_nv12.CPUAccessFlags = D3D11_CPU_ACCESS_READ;
    hr = ID3D11Device_CreateTexture2D(enc->d3d_dev, &st_nv12, NULL, &enc->nv12_cpu_staging);
    return hr;
}

MFHWEncoder* mf_hw_create(
    int codec_id,
    int width,
    int height,
    int fps,
    int bitrate_kbps,
    uintptr_t d3d11_device_ptr,
    char* out_name,
    int out_name_cap,
    char* out_err,
    int out_err_cap
) {
    MFHWEncoder* enc = (MFHWEncoder*)calloc(1, sizeof(MFHWEncoder));
    if (!enc) {
        set_err(out_err, out_err_cap, "calloc failed", E_OUTOFMEMORY);
        return NULL;
    }
    enc->codec_id = codec_id;
    enc->width = width;
    enc->height = height;
    enc->fps = fps > 0 ? fps : 30;
    enc->bitrate_kbps = bitrate_kbps > 0 ? bitrate_kbps : 4000;

    HRESULT hr_com = CoInitializeEx(NULL, COINIT_MULTITHREADED);
    if (hr_com == S_OK || hr_com == S_FALSE) {
        enc->com_initialized = 1;
        enc->com_thread_id = GetCurrentThreadId();
    }

    HRESULT hr = ensure_mf_started();
    if (FAILED(hr)) {
        set_err(out_err, out_err_cap, "MFStartup failed", hr);
        mf_hw_destroy(enc);
        return NULL;
    }

    if (d3d11_device_ptr != 0) {
        enc->d3d_dev = (ID3D11Device*)d3d11_device_ptr;
        ID3D11Device_AddRef(enc->d3d_dev);
        ID3D11Device_GetImmediateContext(enc->d3d_dev, &enc->d3d_ctx);
        enc->device_shared = 1;
    } else {
        // Sem device do capturer: tenta default e adaptadores hardware, sempre
        // validando ID3D11VideoDevice antes de seguir.
        hr = create_video_support_device(NULL, &enc->d3d_dev, &enc->d3d_ctx);
        if (FAILED(hr)) {
            set_err(out_err, out_err_cap, "D3D11CreateDevice(VIDEO_SUPPORT) falhou em todos os adaptadores", hr);
            mf_hw_destroy(enc);
            return NULL;
        }
        enc->device_shared = 0;
    }

    // O device do capturer go-d3d é criado com flags=0 (sem VIDEO_SUPPORT) e
    // não responde ID3D11VideoDevice. Se isso acontecer, recriamos um device
    // próprio COM SUPORTE A VÍDEO, no MESMO adaptador DXGI do capturer. Criar
    // em NULL podia escolher outro adaptador (típico em sessão de serviço) e
    // continuar sem ID3D11VideoDevice (0x80004002).
    if (!d3d11_supports_video_device(enc->d3d_dev)) {
        IDXGIAdapter* preferred = d3d11_get_adapter(enc->d3d_dev);
        if (enc->d3d_ctx) {
            ID3D11DeviceContext_Release(enc->d3d_ctx);
            enc->d3d_ctx = NULL;
        }
        if (enc->d3d_dev) {
            ID3D11Device_Release(enc->d3d_dev);
            enc->d3d_dev = NULL;
        }
        hr = create_video_support_device(preferred, &enc->d3d_dev, &enc->d3d_ctx);
        if (preferred) IDXGIAdapter_Release(preferred);
        if (FAILED(hr)) {
            set_err(out_err, out_err_cap, "D3D11CreateDevice(VIDEO_SUPPORT) falhou nos adaptadores", hr);
            mf_hw_destroy(enc);
            return NULL;
        }
        enc->device_shared = 0;
    }

    ID3D10Multithread* mt = NULL;
    if (SUCCEEDED(ID3D11Device_QueryInterface(enc->d3d_dev, &DISC_IID_ID3D10Multithread, (void**)&mt)) && mt) {
        ID3D10Multithread_SetMultithreadProtected(mt, TRUE);
        ID3D10Multithread_Release(mt);
    }

    UINT reset_token = 0;
    hr = MFCreateDXGIDeviceManager(&reset_token, &enc->dev_mgr);
    if (FAILED(hr)) {
        set_err(out_err, out_err_cap, "MFCreateDXGIDeviceManager failed", hr);
        mf_hw_destroy(enc);
        return NULL;
    }
    hr = IMFDXGIDeviceManager_ResetDevice(enc->dev_mgr, (IUnknown*)enc->d3d_dev, reset_token);
    if (FAILED(hr)) {
        set_err(out_err, out_err_cap, "IMFDXGIDeviceManager_ResetDevice failed", hr);
        mf_hw_destroy(enc);
        return NULL;
    }

    const char* vp_stage = NULL;
    hr = init_video_processor(enc, &vp_stage);
    if (FAILED(hr)) {
        char msg[160];
        snprintf(msg, sizeof(msg), "init_video_processor(%s) failed", vp_stage ? vp_stage : "?");
        set_err(out_err, out_err_cap, msg, hr);
        mf_hw_destroy(enc);
        return NULL;
    }

    const GUID target_sub = (codec_id == 2) ? DISC_MFVideoFormat_AV1 : DISC_MFVideoFormat_H264;
    MFT_REGISTER_TYPE_INFO out_info = {DISC_MFMediaType_Video, target_sub};
    IMFActivate** acts = NULL;
    UINT32 count = 0;
    const UINT32 enum_flags = DISC_MFT_ENUM_FLAG_HARDWARE | DISC_MFT_ENUM_FLAG_ASYNCMFT | DISC_MFT_ENUM_FLAG_SORTANDFILTER;
    hr = MFTEnumEx(DISC_MFT_CATEGORY_VIDEO_ENCODER, enum_flags, NULL, &out_info, &acts, &count);
    if (FAILED(hr) || count == 0) {
        set_err(out_err, out_err_cap, "no hardware MFT encoder found", FAILED(hr) ? hr : E_FAIL);
        if (acts) CoTaskMemFree(acts);
        mf_hw_destroy(enc);
        return NULL;
    }

    int mft_ready = 0;
    for (UINT32 i = 0; i < count; i++) {
        IMFTransform* cand = NULL;
        hr = IMFActivate_ActivateObject(acts[i], &IID_IMFTransform, (void**)&cand);
        if (FAILED(hr) || !cand) continue;

        classify_mft_vendor(acts[i], NULL, 0, out_name, out_name_cap);

        int cand_async = 0;
        IMFAttributes* attrs = NULL;
        if (SUCCEEDED(IMFTransform_GetAttributes(cand, &attrs)) && attrs) {
            UINT32 async_val = 0;
            if (SUCCEEDED(IMFAttributes_GetUINT32(attrs, &DISC_MF_TRANSFORM_ASYNC, &async_val)) && async_val != 0) {
                cand_async = 1;
            }
            IMFAttributes_SetUINT32(attrs, &DISC_MF_TRANSFORM_ASYNC_UNLOCK, TRUE);
            IMFAttributes_Release(attrs);
        }

        hr = IMFTransform_ProcessMessage(cand, MFT_MESSAGE_SET_D3D_MANAGER, (ULONG_PTR)enc->dev_mgr);
        enc->use_d3d_manager = SUCCEEDED(hr) ? 1 : 0;

        IMFMediaType* out_type = NULL;
        hr = MFCreateMediaType(&out_type);
        if (FAILED(hr) || !out_type) {
            IMFTransform_Release(cand);
            continue;
        }
        IMFMediaType_SetGUID(out_type, &DISC_MF_MT_MAJOR_TYPE, &DISC_MFMediaType_Video);
        IMFMediaType_SetGUID(out_type, &DISC_MF_MT_SUBTYPE, &target_sub);
        IMFMediaType_SetUINT32(out_type, &DISC_MF_MT_AVG_BITRATE, (UINT32)(enc->bitrate_kbps * 1000));
        IMFMediaType_SetUINT32(out_type, &DISC_MF_MT_INTERLACE_MODE, MFVideoInterlace_Progressive);
        IMFMediaType_SetUINT64(out_type, &DISC_MF_MT_FRAME_SIZE, pack_u32_pair((UINT32)enc->width, (UINT32)enc->height));
        IMFMediaType_SetUINT64(out_type, &DISC_MF_MT_FRAME_RATE, pack_u32_pair((UINT32)enc->fps, 1));
        IMFMediaType_SetUINT64(out_type, &DISC_MF_MT_PIXEL_ASPECT_RATIO, pack_u32_pair(1, 1));
        IMFMediaType_SetUINT32(out_type, &DISC_MF_MT_YUV_MATRIX, DISC_MFVideoTransferMatrix_BT709);
        IMFMediaType_SetUINT32(out_type, &DISC_MF_MT_VIDEO_NOMINAL_RANGE, DISC_MFNominalRange_16_235);
        if (codec_id == 1) {
            IMFMediaType_SetUINT32(out_type, &DISC_MF_MT_MPEG2_PROFILE, DISC_eAVEncH264VProfile_Main);
        }

        IMFMediaType* in_type = NULL;
        hr = MFCreateMediaType(&in_type);
        if (FAILED(hr) || !in_type) {
            IMFMediaType_Release(out_type);
            IMFTransform_Release(cand);
            continue;
        }
        IMFMediaType_SetGUID(in_type, &DISC_MF_MT_MAJOR_TYPE, &DISC_MFMediaType_Video);
        IMFMediaType_SetGUID(in_type, &DISC_MF_MT_SUBTYPE, &DISC_MFVideoFormat_NV12);
        IMFMediaType_SetUINT32(in_type, &DISC_MF_MT_INTERLACE_MODE, MFVideoInterlace_Progressive);
        IMFMediaType_SetUINT64(in_type, &DISC_MF_MT_FRAME_SIZE, pack_u32_pair((UINT32)enc->width, (UINT32)enc->height));
        IMFMediaType_SetUINT64(in_type, &DISC_MF_MT_FRAME_RATE, pack_u32_pair((UINT32)enc->fps, 1));
        IMFMediaType_SetUINT64(in_type, &DISC_MF_MT_PIXEL_ASPECT_RATIO, pack_u32_pair(1, 1));
        IMFMediaType_SetUINT32(in_type, &DISC_MF_MT_YUV_MATRIX, DISC_MFVideoTransferMatrix_BT709);
        IMFMediaType_SetUINT32(in_type, &DISC_MF_MT_VIDEO_NOMINAL_RANGE, DISC_MFNominalRange_16_235);

        hr = IMFTransform_SetOutputType(cand, 0, out_type, 0);
        if (FAILED(hr) && codec_id == 1) {
            // Fallback Main -> Baseline -> sem profile explícito.
            IMFMediaType_SetUINT32(out_type, &DISC_MF_MT_MPEG2_PROFILE, DISC_eAVEncH264VProfile_Base);
            hr = IMFTransform_SetOutputType(cand, 0, out_type, 0);
            if (FAILED(hr)) {
                IMFMediaType_DeleteItem(out_type, &DISC_MF_MT_MPEG2_PROFILE);
                hr = IMFTransform_SetOutputType(cand, 0, out_type, 0);
            }
        }
        if (SUCCEEDED(hr)) {
            hr = IMFTransform_SetInputType(cand, 0, in_type, 0);
        } else {
            HRESULT hr_in = IMFTransform_SetInputType(cand, 0, in_type, 0);
            if (SUCCEEDED(hr_in)) {
                hr = IMFTransform_SetOutputType(cand, 0, out_type, 0);
            }
        }
        IMFMediaType_Release(out_type);
        IMFMediaType_Release(in_type);

        if (SUCCEEDED(hr)) {
            enc->mft = cand;
            enc->is_async = cand_async;
            if (cand_async) {
                IMFTransform_QueryInterface(cand, &DISC_IID_IMFMediaEventGenerator, (void**)&enc->event_gen);
            }
            mft_ready = 1;
            break;
        }
        IMFTransform_Release(cand);
    }
    for (UINT32 i = 0; i < count; i++) IMFActivate_Release(acts[i]);
    CoTaskMemFree(acts);
    if (!mft_ready || !enc->mft) {
        char msg[200];
        snprintf(msg, sizeof(msg), "SetInput/OutputType failed for all HW MFTs (ultimo backend=%s)",
            out_name && out_name[0] ? out_name : "?");
        set_err(out_err, out_err_cap, msg, hr);
        mf_hw_destroy(enc);
        return NULL;
    }

    // SPS/PPS out-of-band (somente H.264): consulta o tipo de saida negociado
    // logo apos SetOutputType; alguns MFTs so publicam o blob apos o 1o output.
    if (enc->codec_id == 1) {
        capture_seq_header_from_transform(enc);
    }

    if (SUCCEEDED(IMFTransform_QueryInterface(enc->mft, &DISC_IID_ICodecAPI, (void**)&enc->codec_api)) && enc->codec_api) {
        VARIANT v;
        VariantInit(&v);
        v.vt = VT_BOOL; v.boolVal = VARIANT_TRUE;
        DiscICodecAPI_SetValue(enc->codec_api, &DISC_CODECAPI_AVLowLatencyMode, &v);
        v.vt = VT_UI4; v.ulVal = 0;
        DiscICodecAPI_SetValue(enc->codec_api, &DISC_CODECAPI_AVEncMPVDefaultBPictureCount, &v);
        ULONG gop = (ULONG)(enc->fps * 4);
        if (gop < 30) gop = 30;
        if (gop > 240) gop = 240;
        v.vt = VT_UI4; v.ulVal = gop;
        DiscICodecAPI_SetValue(enc->codec_api, &DISC_CODECAPI_AVEncMPVGOPSize, &v);
        v.vt = VT_UI4; v.ulVal = DISC_eAVEncCommonRateControlMode_PeakConstrainedVBR;
        if (FAILED(DiscICodecAPI_SetValue(enc->codec_api, &DISC_CODECAPI_AVEncCommonRateControlMode, &v))) {
            v.vt = VT_UI4; v.ulVal = DISC_eAVEncCommonRateControlMode_CBR;
            DiscICodecAPI_SetValue(enc->codec_api, &DISC_CODECAPI_AVEncCommonRateControlMode, &v);
        }
        ULONG mean_bps = (ULONG)(enc->bitrate_kbps * 1000);
        v.vt = VT_UI4; v.ulVal = mean_bps;
        DiscICodecAPI_SetValue(enc->codec_api, &DISC_CODECAPI_AVEncCommonMeanBitRate, &v);
        v.vt = VT_UI4; v.ulVal = mean_bps * 2;
        DiscICodecAPI_SetValue(enc->codec_api, &DISC_CODECAPI_AVEncCommonMaxBitRate, &v);
    }

    IMFTransform_ProcessMessage(enc->mft, MFT_MESSAGE_NOTIFY_BEGIN_STREAMING, 0);
    IMFTransform_ProcessMessage(enc->mft, MFT_MESSAGE_NOTIFY_START_OF_STREAM, 0);

    return enc;
}

// Espera por um evento do MFT assincrono com TETO de tempo real via GetTickCount64.
// Com timer default do Windows em 15.6ms, contar iteracoes de Sleep(1) estourava
// 50ms para ~780ms; usando deadline real respeitamos o limite em ms.
static MediaEventType wait_transform_event(MFHWEncoder* enc, int max_ms) {
    ULONGLONG deadline = GetTickCount64() + (ULONGLONG)(max_ms > 0 ? max_ms : 0);
    for (;;) {
        IMFMediaEvent* ev = NULL;
        HRESULT hr = IMFMediaEventGenerator_GetEvent(enc->event_gen, DISC_MF_EVENT_FLAG_NO_WAIT, &ev);
        if (SUCCEEDED(hr) && ev) {
            MediaEventType met = 0;
            IMFMediaEvent_GetType(ev, &met);
            IMFMediaEvent_Release(ev);
            return met;
        }
        if (GetTickCount64() >= deadline) {
            return 0;
        }
        Sleep(1);
    }
}

// Drena um sample de saída pendente quando um MFT assíncrono retorna
// MF_E_NOTACCEPTING por estar com a fila de saída cheia.
static HRESULT drain_discard_one_output(MFHWEncoder* enc) {
    MFT_OUTPUT_STREAM_INFO osi;
    memset(&osi, 0, sizeof(osi));
    IMFTransform_GetOutputStreamInfo(enc->mft, 0, &osi);
    int driver_allocates = (osi.dwFlags & (MFT_OUTPUT_STREAM_PROVIDES_SAMPLES | MFT_OUTPUT_STREAM_CAN_PROVIDE_SAMPLES)) != 0;

    MFT_OUTPUT_DATA_BUFFER odb;
    memset(&odb, 0, sizeof(odb));
    if (!driver_allocates) {
        IMFSample* out_sample = NULL;
        IMFMediaBuffer* out_mbuf = NULL;
        UINT32 sz = osi.cbSize > 0 ? osi.cbSize : (UINT32)(enc->width * enc->height);
        if (FAILED(MFCreateMemoryBuffer(sz, &out_mbuf))) return E_OUTOFMEMORY;
        if (FAILED(MFCreateSample(&out_sample))) {
            IMFMediaBuffer_Release(out_mbuf);
            return E_OUTOFMEMORY;
        }
        IMFSample_AddBuffer(out_sample, out_mbuf);
        IMFMediaBuffer_Release(out_mbuf);
        odb.pSample = out_sample;
    }

    DWORD status = 0;
    HRESULT hr = IMFTransform_ProcessOutput(enc->mft, 0, 1, &odb, &status);
    // O AV1 da AMD também devolve E_UNEXPECTED quando ProcessOutput é chamado
    // imediatamente depois do ProcessInput/NeedMoreInput. Espera curta antes de
    // concluir que não há saída drenável (o laço de retry de ProcessInput
    // precisa desta saída para aceitar o próximo quadro).
    for (int retry = 0; retry < 20 && hr == E_UNEXPECTED; retry++) {
        Sleep(1);
        status = 0;
        hr = IMFTransform_ProcessOutput(enc->mft, 0, 1, &odb, &status);
    }
    if (odb.pEvents) IMFCollection_Release(odb.pEvents);
    if (odb.pSample) IMFSample_Release(odb.pSample);
    if (hr == DISC_MF_E_TRANSFORM_STREAM_CHANGE) {
        IMFMediaType* new_out = NULL;
        if (SUCCEEDED(IMFTransform_GetOutputAvailableType(enc->mft, 0, 0, &new_out)) && new_out) {
            if (SUCCEEDED(IMFTransform_SetOutputType(enc->mft, 0, new_out, 0))) {
                if (enc->seq_header) {
                    free(enc->seq_header);
                    enc->seq_header = NULL;
                    enc->seq_header_len = 0;
                }
                if (enc->codec_id == 1) {
                    capture_seq_header_from_type(enc, new_out);
                }
            }
            IMFMediaType_Release(new_out);
        }
    }
    if (enc->pending_outputs > 0) {
        enc->pending_outputs--;
    }
    return hr;
}

static int encode_nv12_surface(
    MFHWEncoder* enc,
    int64_t pts_100ns,
    int force_keyframe,
    uint8_t** out_data,
    int* out_len,
    int* out_is_keyframe
) {
    if (force_keyframe && enc->codec_api) {
        VARIANT v;
        VariantInit(&v);
        v.vt = VT_UI4; v.ulVal = 1;
        DiscICodecAPI_SetValue(enc->codec_api, &DISC_CODECAPI_AVEncVideoForceKeyFrame, &v);
    }

    ID3D11Texture2D* cur_nv12 = enc->nv12_tex[enc->nv12_ring_idx];
    IMFMediaBuffer* buf = NULL;
    HRESULT hr = E_FAIL;
    if (enc->use_d3d_manager) {
        hr = MFCreateDXGISurfaceBuffer(&DISC_IID_ID3D11Texture2D, (IUnknown*)cur_nv12, 0, FALSE, &buf);
    } else {
        ID3D11DeviceContext_CopyResource(enc->d3d_ctx, (ID3D11Resource*)enc->nv12_cpu_staging, (ID3D11Resource*)cur_nv12);
        D3D11_MAPPED_SUBRESOURCE mapped;
        hr = ID3D11DeviceContext_Map(enc->d3d_ctx, (ID3D11Resource*)enc->nv12_cpu_staging, 0, D3D11_MAP_READ, 0, &mapped);
        if (SUCCEEDED(hr)) {
            DWORD nv12_size = (DWORD)(enc->width * enc->height * 3 / 2);
            hr = MFCreateMemoryBuffer(nv12_size, &buf);
            if (SUCCEEDED(hr)) {
                BYTE* dst = NULL;
                hr = IMFMediaBuffer_Lock(buf, &dst, NULL, NULL);
                if (SUCCEEDED(hr)) {
                    const BYTE* src = (const BYTE*)mapped.pData;
                    for (int row = 0; row < enc->height; row++) {
                        memcpy(dst + row * enc->width, src + row * mapped.RowPitch, (size_t)enc->width);
                    }
                    BYTE* uv_dst = dst + (enc->width * enc->height);
                    const BYTE* uv_src = src + (enc->height * mapped.RowPitch);
                    for (int row = 0; row < enc->height / 2; row++) {
                        memcpy(uv_dst + row * enc->width, uv_src + row * mapped.RowPitch, (size_t)enc->width);
                    }
                    IMFMediaBuffer_Unlock(buf);
                    hr = IMFMediaBuffer_SetCurrentLength(buf, nv12_size);
                }
            }
            ID3D11DeviceContext_Unmap(enc->d3d_ctx, (ID3D11Resource*)enc->nv12_cpu_staging, 0);
        }
    }
    if (FAILED(hr) || !buf) {
        if (buf) IMFMediaBuffer_Release(buf);
        return -1;
    }

    IMFSample* sample = NULL;
    hr = MFCreateSample(&sample);
    if (FAILED(hr)) {
        IMFMediaBuffer_Release(buf);
        return -1;
    }
    IMFSample_AddBuffer(sample, buf);
    IMFMediaBuffer_Release(buf);
    IMFSample_SetSampleTime(sample, pts_100ns);
    IMFSample_SetSampleDuration(sample, 10000000LL / enc->fps);

    if (enc->is_async && enc->event_gen && !enc->need_input_ready) {
        // Espera (com teto) o MFT pedir entrada; preserva METransformHaveOutput
        // em pending_outputs para nao perder o sinal de saida pronta.
        for (int ev_try = 0; ev_try < 8 && !enc->need_input_ready; ev_try++) {
            MediaEventType met = wait_transform_event(enc, 50);
            if (met == 0) break;
            if (met == DISC_METransformNeedInput) {
                enc->need_input_ready = 1;
            } else if (met == DISC_METransformHaveOutput) {
                enc->pending_outputs++;
            }
        }
    }

    hr = IMFTransform_ProcessInput(enc->mft, 0, sample, 0);
    if (hr == DISC_MF_E_NOTACCEPTING) {
        // Intel QSV/AMD AV1: a entrada anterior pode ainda ocupar a fila.
        // No MFT assíncrono esperamos NeedInput/HaveOutput. O AV1 da AMD se
        // declara SÍNCRONO (async=0), mas devolve NOTACCEPTING no 2º quadro
        // porque há saída pendente; sem drenar, todo encode caía em -2.
        if (enc->is_async && enc->event_gen) {
            for (int attempt = 0; attempt < 20 && hr == DISC_MF_E_NOTACCEPTING; attempt++) {
                if (enc->pending_outputs > 0) {
                    drain_discard_one_output(enc);
                    hr = IMFTransform_ProcessInput(enc->mft, 0, sample, 0);
                    continue;
                }
                MediaEventType met = wait_transform_event(enc, 50);
                if (met == DISC_METransformNeedInput) {
                    hr = IMFTransform_ProcessInput(enc->mft, 0, sample, 0);
                } else if (met == DISC_METransformHaveOutput) {
                    enc->pending_outputs++;
                    drain_discard_one_output(enc);
                    hr = IMFTransform_ProcessInput(enc->mft, 0, sample, 0);
                } else if (met == 0) {
                    break;
                }
            }
        } else {
            HRESULT drain_hr = S_OK;
            for (int attempt = 0; attempt < 4 && hr == DISC_MF_E_NOTACCEPTING; attempt++) {
                drain_hr = drain_discard_one_output(enc);
                hr = IMFTransform_ProcessInput(enc->mft, 0, sample, 0);
            }
            if (hr == DISC_MF_E_NOTACCEPTING) {
                enc->last_input_drain_hr = drain_hr;
            }
        }
    }
    IMFSample_Release(sample);
    if (FAILED(hr)) {
        enc->last_sample_valid = 1;
        snprintf(enc->last_sample_msg, sizeof(enc->last_sample_msg),
            "ProcessInput falhou codec=%s hr=0x%08lx async=%d event=%d d3d=%d drain=0x%08lx",
            enc->codec_id == 2 ? "av1" : "h264", (unsigned long)hr,
            enc->is_async, enc->event_gen != NULL, enc->use_d3d_manager, (unsigned long)enc->last_input_drain_hr);
        return -2;
    }
    enc->need_input_ready = 0;

    if (enc->is_async && enc->event_gen) {
        int have_output = 0;
        if (enc->pending_outputs > 0) {
            enc->pending_outputs--;
            have_output = 1;
        } else {
            for (int ev_try = 0; ev_try < 8 && !have_output; ev_try++) {
                MediaEventType met = wait_transform_event(enc, 50);
                if (met == 0) break;
                if (met == DISC_METransformHaveOutput) {
                    have_output = 1;
                } else if (met == DISC_METransformNeedInput) {
                    enc->need_input_ready = 1;
                    *out_data = NULL;
                    *out_len = 0;
                    *out_is_keyframe = 0;
                    return 0;
                }
            }
        }
        if (!have_output) {
            *out_data = NULL;
            *out_len = 0;
            *out_is_keyframe = 0;
            return 0;
        }
    }

    MFT_OUTPUT_STREAM_INFO osi;
    memset(&osi, 0, sizeof(osi));
    IMFTransform_GetOutputStreamInfo(enc->mft, 0, &osi);
    int driver_allocates = (osi.dwFlags & (MFT_OUTPUT_STREAM_PROVIDES_SAMPLES | MFT_OUTPUT_STREAM_CAN_PROVIDE_SAMPLES)) != 0;

    MFT_OUTPUT_DATA_BUFFER odb;
    memset(&odb, 0, sizeof(odb));
    if (!driver_allocates) {
        IMFSample* out_sample = NULL;
        IMFMediaBuffer* out_mbuf = NULL;
        UINT32 sz = osi.cbSize > 0 ? osi.cbSize : (UINT32)(enc->width * enc->height);
        if (FAILED(MFCreateMemoryBuffer(sz, &out_mbuf))) return -3;
        if (FAILED(MFCreateSample(&out_sample))) {
            IMFMediaBuffer_Release(out_mbuf);
            return -3;
        }
        IMFSample_AddBuffer(out_sample, out_mbuf);
        IMFMediaBuffer_Release(out_mbuf);
        odb.pSample = out_sample;
    }

    DWORD status = 0;
    hr = IMFTransform_ProcessOutput(enc->mft, 0, 1, &odb, &status);
    if (hr == E_UNEXPECTED) {
        // QUIRK AMD (AMDh264Encoder, Radeon 780M): se ProcessOutput for chamado
        // imediatamente após o ProcessInput o MFT devolve E_UNEXPECTED
        // (0x8000FFFF) — não MF_E_TRANSFORM_NEED_MORE_INPUT. Com ~2 ms de
        // folga a saída fica pronta (3/3 falham sem espera; 3/3 passam com).
        // Retry curto em vez de sleep fixo: em outros drivers a falha não some
        // e o erro continua sendo reportado.
        for (int retry = 0; retry < 20 && hr == E_UNEXPECTED; retry++) {
            Sleep(1);
            status = 0;
            hr = IMFTransform_ProcessOutput(enc->mft, 0, 1, &odb, &status);
        }
    }
    if (odb.pEvents) IMFCollection_Release(odb.pEvents);
    if (hr == MF_E_TRANSFORM_NEED_MORE_INPUT) {
        if (!driver_allocates && odb.pSample) IMFSample_Release(odb.pSample);
        *out_data = NULL;
        *out_len = 0;
        *out_is_keyframe = 0;
        return 0;
    }
    if (hr == DISC_MF_E_TRANSFORM_STREAM_CHANGE) {
        // O MFT avisa que o tipo de saída disponível mudou (comum em HW
        // encoders async): renegocia o output type e atualiza o sequence header.
        if (!driver_allocates && odb.pSample) IMFSample_Release(odb.pSample);
        IMFMediaType* new_out = NULL;
        if (SUCCEEDED(IMFTransform_GetOutputAvailableType(enc->mft, 0, 0, &new_out)) && new_out) {
            if (SUCCEEDED(IMFTransform_SetOutputType(enc->mft, 0, new_out, 0))) {
                if (enc->seq_header) {
                    free(enc->seq_header);
                    enc->seq_header = NULL;
                    enc->seq_header_len = 0;
                }
                if (enc->codec_id == 1) {
                    capture_seq_header_from_type(enc, new_out);
                }
            }
            IMFMediaType_Release(new_out);
        }
        *out_data = NULL;
        *out_len = 0;
        *out_is_keyframe = 0;
        return 0;
    }
    if (FAILED(hr) || !odb.pSample) {
        fprintf(stderr, "[mf-hw][diag] ProcessOutput falhou hr=0x%08lx status=0x%08x sample=%p driver_alloc=%d async=%d d3d=%d outsize=%u\n",
            (unsigned long)hr, (unsigned)status, (void*)odb.pSample, driver_allocates, enc->is_async, enc->use_d3d_manager, (unsigned)osi.cbSize);
        if (odb.pSample) IMFSample_Release(odb.pSample);
        return -4;
    }

    UINT32 clean = 0;
    IMFSample_GetUINT32(odb.pSample, &DISC_MFSampleExtension_CleanPoint, &clean);
    *out_is_keyframe = clean ? 1 : 0;

    IMFMediaBuffer* contiguous = NULL;
    hr = IMFSample_ConvertToContiguousBuffer(odb.pSample, &contiguous);
    IMFSample_Release(odb.pSample);
    if (FAILED(hr) || !contiguous) return -5;

    BYTE* ptr = NULL;
    DWORD cur_len = 0;
    hr = IMFMediaBuffer_Lock(contiguous, &ptr, NULL, &cur_len);
    if (SUCCEEDED(hr) && ptr && cur_len > 0) {
        int prefix = 0;
        if (enc->codec_id == 1) {
            // Validacao Annex-B (estritamente H.264): em uma unica passada detecta
            // SPS (7), PPS (8) e IDR (5). Se um IDR nao traz SPS+PPS in-band mas o
            // MFT expoe sequence header Annex-B valido, prefixamos o header.
            int start_code = annexb_start_code_len(ptr, (int)cur_len);
            int has_sps = 0, has_pps = 0, has_idr = 0;
            if (start_code > 0) {
                annexb_inspect(ptr, (int)cur_len, &has_sps, &has_pps, &has_idr);
            }
            // Alguns MFTs (AMDh264Encoder) NÃO setam MFSampleExtension_CleanPoint:
            // o 1º quadro vinha com SPS+PPS+IDR mas IsKeyframe=false.
            if (!*out_is_keyframe && has_idr) {
                *out_is_keyframe = 1;
            }

            if (!enc->seq_header && enc->seq_header_probe_tries < 5) {
                enc->seq_header_probe_tries++;
                capture_seq_header_from_transform(enc);
            }

            enc->last_sample_valid = 1;
            enc->last_sample_is_keyframe = *out_is_keyframe;
            enc->last_sample_annexb = (start_code > 0) ? 1 : 0;
            enc->last_sample_start_code_len = start_code;
            enc->last_sample_inband_sps_pps = 0;
            enc->seq_header_prepended = 0;

            if (start_code == 0) {
                snprintf(enc->last_sample_msg, sizeof(enc->last_sample_msg),
                         "sample NAO-Annex-B (bytes iniciais %02x %02x %02x %02x, len=%lu); sequence_header=%d bytes",
                         (unsigned)(cur_len > 0 ? ptr[0] : 0), (unsigned)(cur_len > 1 ? ptr[1] : 0),
                         (unsigned)(cur_len > 2 ? ptr[2] : 0), (unsigned)(cur_len > 3 ? ptr[3] : 0),
                         (unsigned long)cur_len, enc->seq_header_len);
            } else {
                int inband_ps = (has_sps && has_pps) ? 1 : 0;
                enc->last_sample_inband_sps_pps = inband_ps;
                if (*out_is_keyframe && !inband_ps &&
                    enc->seq_header && enc->seq_header_len > 0 &&
                    annexb_start_code_len(enc->seq_header, enc->seq_header_len) > 0) {
                    prefix = enc->seq_header_len;
                    enc->seq_header_prepended = 1;
                }
                snprintf(enc->last_sample_msg, sizeof(enc->last_sample_msg),
                         "sample Annex-B (start_code=%d), keyframe=%d, SPS+PPS in-band=%d, sequence_header=%d, prefixado=%d",
                         start_code, *out_is_keyframe, inband_ps, enc->seq_header_len, prefix);
            }
        } else {
            // AV1 (OBU): nao aplica inspecao Annex-B nem prefixo H.264.
            enc->last_sample_valid = 0;
        }

        size_t total = (size_t)cur_len + (size_t)prefix;
        if ((int)total > enc->out_cap) {
            uint8_t* grown = (uint8_t*)realloc(enc->out_buf, total);
            if (!grown) {
                IMFMediaBuffer_Unlock(contiguous);
                IMFMediaBuffer_Release(contiguous);
                return -6;
            }
            enc->out_buf = grown;
            enc->out_cap = (int)total;
        }
        if (prefix > 0 && enc->seq_header) {
            memcpy(enc->out_buf, enc->seq_header, (size_t)prefix);
        }
        memcpy(enc->out_buf + prefix, ptr, cur_len);
        *out_data = enc->out_buf;
        *out_len = (int)total;
    } else {
        *out_data = NULL;
        *out_len = 0;
    }
    if (SUCCEEDED(hr)) {
        IMFMediaBuffer_Unlock(contiguous);
    }
    IMFMediaBuffer_Release(contiguous);
    return 0;
}

static int convert_bgra_tex_to_nv12(MFHWEncoder* enc, ID3D11Texture2D* src_tex) {
    enc->nv12_ring_idx = (enc->nv12_ring_idx + 1) % DISC_NV12_RING_SIZE;

    ID3D11VideoProcessorInputView* in_view = NULL;
    int release_view = 0;
    if (src_tex == enc->staging_bgra && enc->bgra_in_view) {
        in_view = enc->bgra_in_view;
    } else {
        D3D11_VIDEO_PROCESSOR_INPUT_VIEW_DESC ivd;
        memset(&ivd, 0, sizeof(ivd));
        ivd.ViewDimension = D3D11_VPIV_DIMENSION_TEXTURE2D;
        HRESULT hr_iv = ID3D11VideoDevice_CreateVideoProcessorInputView(enc->vid_dev, (ID3D11Resource*)src_tex, enc->vp_enum, &ivd, &in_view);
        if (FAILED(hr_iv) || !in_view) return -1;
        release_view = 1;
    }

    D3D11_VIDEO_PROCESSOR_STREAM stream;
    memset(&stream, 0, sizeof(stream));
    stream.Enable = TRUE;
    stream.pInputSurface = in_view;

    HRESULT hr = ID3D11VideoContext_VideoProcessorBlt(enc->vid_ctx, enc->vp, enc->nv12_out_view[enc->nv12_ring_idx], 0, 1, &stream);
    if (release_view) ID3D11VideoProcessorInputView_Release(in_view);
    return SUCCEEDED(hr) ? 0 : -2;
}

int mf_hw_encode_bgra(
    MFHWEncoder* enc,
    const uint8_t* bgra,
    int stride,
    int64_t pts_100ns,
    int force_keyframe,
    uint8_t** out_data,
    int* out_len,
    int* out_is_keyframe
) {
    if (!enc || !bgra) return -1;
    D3D11_BOX box = {0, 0, 0, (UINT)enc->width, (UINT)enc->height, 1};
    ID3D11DeviceContext_UpdateSubresource(enc->d3d_ctx, (ID3D11Resource*)enc->staging_bgra, 0, &box, bgra, (UINT)stride, 0);
    if (convert_bgra_tex_to_nv12(enc, enc->staging_bgra) != 0) return -2;
    return encode_nv12_surface(enc, pts_100ns, force_keyframe, out_data, out_len, out_is_keyframe);
}

int mf_hw_encode_d3d11_tex(
    MFHWEncoder* enc,
    uintptr_t tex_ptr,
    int64_t pts_100ns,
    int force_keyframe,
    uint8_t** out_data,
    int* out_len,
    int* out_is_keyframe
) {
    if (!enc || tex_ptr == 0) return -1;
    RECT src_rect = {0, 0, enc->width, enc->height};
    ID3D11VideoContext_VideoProcessorSetStreamSourceRect(enc->vid_ctx, enc->vp, 0, TRUE, &src_rect);
    if (convert_bgra_tex_to_nv12(enc, (ID3D11Texture2D*)tex_ptr) != 0) return -2;
    return encode_nv12_surface(enc, pts_100ns, force_keyframe, out_data, out_len, out_is_keyframe);
}

int mf_hw_set_bitrate(MFHWEncoder* enc, int bitrate_kbps) {
    if (!enc || !enc->codec_api || bitrate_kbps <= 0) return -1;
    VARIANT v_mean, v_max;
    VariantInit(&v_mean);
    VariantInit(&v_max);
    v_mean.vt = VT_UI4;
    v_mean.ulVal = (ULONG)(bitrate_kbps * 1000);
    v_max.vt = VT_UI4;
    v_max.ulVal = (ULONG)(bitrate_kbps * 2000);

    HRESULT hr;
    if (bitrate_kbps > enc->bitrate_kbps) {
        // Sobe o teto MaxBitRate ANTES do MeanBitRate para PeakConstrainedVBR não rejeitar.
        DiscICodecAPI_SetValue(enc->codec_api, &DISC_CODECAPI_AVEncCommonMaxBitRate, &v_max);
        hr = DiscICodecAPI_SetValue(enc->codec_api, &DISC_CODECAPI_AVEncCommonMeanBitRate, &v_mean);
    } else {
        hr = DiscICodecAPI_SetValue(enc->codec_api, &DISC_CODECAPI_AVEncCommonMeanBitRate, &v_mean);
        DiscICodecAPI_SetValue(enc->codec_api, &DISC_CODECAPI_AVEncCommonMaxBitRate, &v_max);
    }
    if (SUCCEEDED(hr)) enc->bitrate_kbps = bitrate_kbps;
    return SUCCEEDED(hr) ? 0 : -1;
}

int mf_hw_device_shared(MFHWEncoder* enc) {
    return enc ? enc->device_shared : 0;
}

void mf_hw_last_sample_info(MFHWEncoder* enc, MFHWLastSampleInfo* out) {
    if (!out) return;
    memset(out, 0, sizeof(*out));
    if (!enc) return;
    out->valid = enc->last_sample_valid;
    out->is_keyframe = enc->last_sample_is_keyframe;
    out->is_annexb = enc->last_sample_annexb;
    out->start_code_len = enc->last_sample_start_code_len;
    out->had_inband_sps_pps = enc->last_sample_inband_sps_pps;
    out->seq_header_len = enc->seq_header_len;
    out->prepended_seq_header = enc->seq_header_prepended;
    snprintf(out->msg, sizeof(out->msg), "%s", enc->last_sample_msg);
}

void mf_hw_destroy(MFHWEncoder* enc) {
    if (!enc) return;
    if (enc->mft) {
        IMFTransform_ProcessMessage(enc->mft, MFT_MESSAGE_NOTIFY_END_OF_STREAM, 0);
        IMFShutdown* shutdown = NULL;
        if (SUCCEEDED(IMFTransform_QueryInterface(enc->mft, &DISC_IID_IMFShutdown, (void**)&shutdown)) && shutdown) {
            IMFShutdown_Shutdown(shutdown);
            IMFShutdown_Release(shutdown);
        }
        IMFTransform_Release(enc->mft);
    }
    if (enc->event_gen) IMFMediaEventGenerator_Release(enc->event_gen);
    if (enc->codec_api) DiscICodecAPI_Release(enc->codec_api);
    for (int i = 0; i < DISC_NV12_RING_SIZE; i++) {
        if (enc->nv12_out_view[i]) ID3D11VideoProcessorOutputView_Release(enc->nv12_out_view[i]);
        if (enc->nv12_tex[i]) ID3D11Texture2D_Release(enc->nv12_tex[i]);
    }
    if (enc->nv12_cpu_staging) ID3D11Texture2D_Release(enc->nv12_cpu_staging);
    if (enc->bgra_in_view) ID3D11VideoProcessorInputView_Release(enc->bgra_in_view);
    if (enc->staging_bgra) ID3D11Texture2D_Release(enc->staging_bgra);
    if (enc->vp) ID3D11VideoProcessor_Release(enc->vp);
    if (enc->vp_enum) ID3D11VideoProcessorEnumerator_Release(enc->vp_enum);
    if (enc->vid_ctx) ID3D11VideoContext_Release(enc->vid_ctx);
    if (enc->vid_dev) ID3D11VideoDevice_Release(enc->vid_dev);
    if (enc->dev_mgr) IMFDXGIDeviceManager_Release(enc->dev_mgr);
    if (enc->d3d_ctx) ID3D11DeviceContext_Release(enc->d3d_ctx);
    if (enc->d3d_dev) ID3D11Device_Release(enc->d3d_dev);
    if (enc->out_buf) free(enc->out_buf);
    if (enc->seq_header) free(enc->seq_header);
    if (enc->com_initialized && GetCurrentThreadId() == enc->com_thread_id) {
        CoUninitialize();
    }
    free(enc);
}
